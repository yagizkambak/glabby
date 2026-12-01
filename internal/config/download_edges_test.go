package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseSizeEdges(t *testing.T) {
	const maxGiB = int64(1)<<33 - 1 // largest whole GiB count that fits in int64
	good := map[string]int64{
		"9223372036854775807": 1<<63 - 1,
		"8589934591GiB":       maxGiB << 30,
		"0001":                1,
		"1kib":                1 << 10,
		"1 B":                 1,
	}
	for in, want := range good {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"8589934592GiB", "9223372036854775808", "+5", "0x10", "1e3", "1_000", "١٢", "1KB", "1MB", "1,5GiB", "1 GiB x", "\x00", "0GiB", "00"} {
		if got, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) = %d accepted", in, got)
		}
	}
}

func TestDownloadKeysFromYAML(t *testing.T) {
	// a bare number is the usual way to write bytes; YAML hands it over as an int
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("download_dir: ~/dl\ndownload_max_size: 1048576\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadLenient(p)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := cfg.MaxDownload(); err != nil || n != 1<<20 || cfg.DownloadDir != "~/dl" {
		t.Fatalf("n = %d, err = %v, dir = %q", n, err, cfg.DownloadDir)
	}
}
