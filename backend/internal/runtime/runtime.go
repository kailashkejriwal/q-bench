// Package runtime starts and inspects Qdrant containers.
package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"

	"qbench/internal/contract"
)

const ManagedLabel = "qbench.managed"

type ContainerSpec struct {
	Name   string
	Image  string
	Labels map[string]string
	// Volumes are container paths backed by anonymous volumes; they are deleted with the container.
	Volumes       []string
	Env           map[string]string
	CPUs          string
	Memory        string
	ContainerPort int
}

type Container struct {
	ID       string
	HostPort int
}

type Runtime interface {
	Start(ctx context.Context, spec ContainerSpec) (Container, error)
	Stats(ctx context.Context, id string) (*contract.ContainerSample, error)
	// PathSize returns the size in bytes of a path inside the container.
	PathSize(ctx context.Context, id, path string) (int64, error)
	Remove(ctx context.Context, id string) error
	RemoveManaged(ctx context.Context) error
}

// DockerCLI drives the docker CLI, which works the same with local engines and Docker Desktop contexts.
type DockerCLI struct{ Bin string }

func (d DockerCLI) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, d.Bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (d DockerCLI) Start(ctx context.Context, s ContainerSpec) (Container, error) {
	args := []string{"run", "-d", "--name", s.Name, "-p", fmt.Sprintf("127.0.0.1::%d", s.ContainerPort)}
	for k, v := range s.Labels {
		args = append(args, "--label", k+"="+v)
	}
	for _, v := range s.Volumes {
		args = append(args, "-v", v)
	}
	for k, v := range s.Env {
		args = append(args, "-e", k+"="+v)
	}
	if s.CPUs != "" {
		args = append(args, "--cpus", s.CPUs)
	}
	if s.Memory != "" {
		args = append(args, "--memory", s.Memory)
	}
	args = append(args, s.Image)
	id, err := d.run(ctx, args...)
	if err != nil {
		return Container{}, err
	}
	out, err := d.run(ctx, "port", id, fmt.Sprintf("%d/tcp", s.ContainerPort))
	if err != nil {
		return Container{ID: id}, err
	}
	_, portStr, err := net.SplitHostPort(strings.SplitN(out, "\n", 2)[0])
	if err != nil {
		return Container{ID: id}, fmt.Errorf("parse docker port output %q: %w", out, err)
	}
	port, err := strconv.Atoi(portStr)
	return Container{ID: id, HostPort: port}, err
}

func (d DockerCLI) Stats(ctx context.Context, id string) (*contract.ContainerSample, error) {
	out, err := d.run(ctx, "stats", "--no-stream", "--format", "{{json .}}", id)
	if err != nil {
		return nil, err
	}
	return ParseDockerStats(out)
}

func (d DockerCLI) PathSize(ctx context.Context, id, path string) (int64, error) {
	out, err := d.run(ctx, "exec", id, "du", "-sk", path)
	if err != nil {
		return 0, err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return 0, fmt.Errorf("unexpected du output %q", out)
	}
	kb, err := strconv.ParseInt(f[0], 10, 64)
	return kb * 1024, err
}

func (d DockerCLI) Remove(ctx context.Context, id string) error {
	_, err := d.run(ctx, "rm", "-f", "-v", id)
	return err
}

func (d DockerCLI) RemoveManaged(ctx context.Context) error {
	out, err := d.run(ctx, "ps", "-aq", "--filter", "label="+ManagedLabel+"=true")
	if err != nil || out == "" {
		return err
	}
	_, err = d.run(ctx, append([]string{"rm", "-f", "-v"}, strings.Fields(out)...)...)
	return err
}

// ParseDockerStats parses one line of `docker stats --format '{{json .}}'`.
func ParseDockerStats(line string) (*contract.ContainerSample, error) {
	var raw struct {
		CPUPerc  string `json:"CPUPerc"`
		MemUsage string `json:"MemUsage"`
		BlockIO  string `json:"BlockIO"`
	}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, fmt.Errorf("docker stats: %w", err)
	}
	cpu, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(raw.CPUPerc), "%"), 64)
	if err != nil {
		return nil, fmt.Errorf("docker stats CPUPerc %q: %w", raw.CPUPerc, err)
	}
	mem, limit, err := splitPair(raw.MemUsage)
	if err != nil {
		return nil, fmt.Errorf("docker stats MemUsage: %w", err)
	}
	read, write, err := splitPair(raw.BlockIO)
	if err != nil {
		return nil, fmt.Errorf("docker stats BlockIO: %w", err)
	}
	return &contract.ContainerSample{CPUPercent: cpu, MemoryBytes: mem, MemoryLimit: limit, BlockReadBytes: read, BlockWriteBytes: write}, nil
}

func splitPair(s string) (int64, int64, error) {
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		return 0, 0, fmt.Errorf("expected 'x / y', got %q", s)
	}
	x, err := ParseSize(a)
	if err != nil {
		return 0, 0, err
	}
	y, err := ParseSize(b)
	return x, y, err
}

var sizeUnits = map[string]float64{
	"B": 1, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
	"KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40,
}

// ParseSize parses docker's human sizes ("12.5MiB", "1.2kB", "0B").
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i <= 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	mult, ok := sizeUnits[s[i:]]
	if !ok {
		return 0, fmt.Errorf("unknown size unit in %q", s)
	}
	return int64(n * mult), nil
}
