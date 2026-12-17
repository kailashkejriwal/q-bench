// Command qbench-server runs the Q-Bench backend API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"qbench/internal/api"
	"qbench/internal/auth"
	"qbench/internal/catalog"
	"qbench/internal/chat"
	"qbench/internal/config"
	"qbench/internal/contract"
	"qbench/internal/datasets"
	"qbench/internal/executor"
	"qbench/internal/hostinfo"
	"qbench/internal/llm"
	"qbench/internal/runs"
	"qbench/internal/runtime"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var schema contract.Schema
	raw, err := os.ReadFile(cfg.SchemaPath)
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return fmt.Errorf("schema %s: %w", cfg.SchemaPath, err)
	}
	fileCat, err := catalog.NewFileCatalog(cfg.CatalogPath, cfg.CatalogRefresh, cfg.AllowedDownloadHosts)
	if err != nil {
		return err
	}
	cat := catalog.WithVectorRange(fileCat, catalog.MinVectors, catalog.MaxVectors)
	store, err := datasets.OpenFSStore(filepath.Join(cfg.DataDir, "datasets"), &http.Client{})
	if err != nil {
		return err
	}

	docker := runtime.DockerCLI{Bin: cfg.DockerBin}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	if err := docker.RemoveManaged(cleanupCtx); err != nil {
		log.Printf("warning: could not remove leftover Qdrant containers (is Docker running?): %v", err)
	}
	cancel()

	exec := &executor.Local{
		Runtime: docker,
		Resolve: func(ref contract.DatasetRef) (string, error) {
			d, ok := cat.Get(ref.ID)
			if !ok || d.Version != ref.Version || d.Source.Checksum != ref.Checksum {
				return "", fmt.Errorf("dataset %s@%s is no longer in the catalog", ref.ID, ref.Version)
			}
			return store.ReadyPath(d)
		},
		Cfg: executor.LocalConfig{
			Image: cfg.QdrantImage, CPUs: cfg.QdrantCPUs, Memory: cfg.QdrantMemory, DataDir: cfg.DataDir,
			SearchParallel: cfg.SearchParallel, MaxQueries: cfg.MaxQueries, WarmupQueries: cfg.WarmupQueries,
			UploadBatch: cfg.UploadBatchSize, UploadParallel: cfg.UploadParallel,
			SampleInterval: cfg.SampleInterval, IndexingTimeout: cfg.IndexingTimeout, KeepContainer: cfg.KeepContainer,
		},
	}
	mgr, err := runs.Open(runs.Deps{
		Root: filepath.Join(cfg.DataDir, "runs"), Schema: schema, Catalog: cat, Datasets: store,
		Executor: exec, MaxConcurrent: cfg.MaxConcurrentRuns,
	})
	if err != nil {
		return err
	}

	hostProvider := hostinfo.Provider{DataDir: cfg.DataDir, QdrantCPUs: cfg.QdrantCPUs, QdrantMemory: cfg.QdrantMemory}

	authStore := auth.New(auth.Options{IdleTimeout: cfg.SessionIdleTimeout, AbsoluteLifetime: cfg.SessionAbsoluteLifetime})
	// Live chat is always enabled; no QBENCH_LLM_ENABLED flag needed. Gateway still requires per-user NuToken.
	gw := &llm.Client{BaseURL: cfg.LLMAPIBase, MaxTokens: cfg.LLMMaxTokens, Timeout: cfg.LLMTimeout}
	chatMgr := chat.NewManager(schema, cat, store, gw, chat.Options{
		DefaultModel: cfg.LLMModel, CompatibleModels: cfg.LLMCompatibleModels, MaxToolRounds: cfg.LLMToolRounds})
	log.Printf("chat assistant enabled: gateway %s, default model %s, reviewed models %v", cfg.LLMAPIBase, cfg.LLMModel, cfg.LLMCompatibleModels)
	// Startup/configuration message showing canonical public origin and loopback forwarding policy
	log.Printf("CORS config: canonical public origin=%q CORSOrigins=%v loopback forwarding enabled=%v (configure via QBENCH_ALLOW_LOOPBACK_ORIGINS=true|false, canonical via QBENCH_PUBLIC_ORIGIN)", cfg.PublicOrigin, cfg.CORSOrigins, cfg.AllowLoopbackOrigins)

	secure := cfg.SessionCookieSecure
	srv := &http.Server{
		Addr: cfg.Addr,
		Handler: (&api.Server{
			Schema: schema, Catalog: cat, Datasets: store, Runs: mgr, HostInfo: hostProvider, CORSOrigins: cfg.CORSOrigins, AllowLoopbackOrigins: cfg.AllowLoopbackOrigins, Chat: chatMgr,
			Auth: authStore, SessionCookieName: cfg.SessionCookieName, SessionCookieSecure: &secure,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() {
		log.Printf("qbench-server listening on %s (data dir %s)", cfg.Addr, cfg.DataDir)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	log.Print("shutting down: cancelling active runs")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelShutdown()
	// Runs first: ending them closes open SSE streams, which srv.Shutdown would otherwise wait on.
	if err := mgr.Shutdown(shutdownCtx); err != nil {
		log.Printf("warning: runs did not stop cleanly: %v", err)
	}
	_ = srv.Shutdown(shutdownCtx)
	store.Close()
	return nil
}
