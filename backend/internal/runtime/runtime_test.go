package runtime

import "testing"

func TestParseSize(t *testing.T) {
	cases := map[string]int64{
		"0B": 0, "512B": 512, "1.5kB": 1500, "2MB": 2_000_000, "1GB": 1_000_000_000,
		"1KiB": 1024, "20.5MiB": 21495808, "7.654GiB": 8218419920,
	}
	for in, want := range cases {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "MiB", "12XB", "--"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) should fail", bad)
		}
	}
}

func TestParseDockerStats(t *testing.T) {
	line := `{"BlockIO":"1.2MB / 3.4GB","CPUPerc":"153.27%","Container":"abc","MemPerc":"1.2%","MemUsage":"512MiB / 7.654GiB","Name":"qbench-x","NetIO":"1kB / 2kB","PIDs":"40"}`
	s, err := ParseDockerStats(line)
	if err != nil {
		t.Fatal(err)
	}
	if s.CPUPercent != 153.27 || s.MemoryBytes != 512<<20 || s.MemoryLimit != 8218419920 ||
		s.BlockReadBytes != 1_200_000 || s.BlockWriteBytes != 3_400_000_000 {
		t.Fatalf("parsed %+v", s)
	}
	if _, err := ParseDockerStats(`{"CPUPerc":"--","MemUsage":"0B / 0B","BlockIO":"0B / 0B"}`); err == nil {
		t.Fatal("expected error for a stopped container's stats")
	}
}
