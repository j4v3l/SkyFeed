package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestVersionDoesNotRequireRuntimeConfiguration(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = write
	t.Cleanup(func() { os.Stdout = original })

	if err := execute(context.Background(), []string{"version"}); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	output := make([]byte, 256)
	count, err := read.Read(output)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(output[:count]); !strings.Contains(got, "skyfeed-agent version=") {
		t.Fatalf("version output = %q", got)
	}
}

func TestConfigCheckUsesNoCredentialsOrNetwork(t *testing.T) {
	t.Setenv("SKYFEED_AGENT_SERVER_URL", "https://hub.example.invalid")
	t.Setenv("SKYFEED_ADSB_BASE_URL", "http://receiver.example.invalid/data")
	t.Setenv("SKYFEED_AGENT_STATE_DIR", t.TempDir())
	t.Setenv("SKYFEED_AGENT_ALLOW_PRIVATE_HTTP", "false")
	t.Setenv("SKYFEED_AGENT_ENROLLMENT_FILE", "/missing/enrollment")
	t.Setenv("SKYFEED_AIRCRAFT_POLL", "1s")
	t.Setenv("SKYFEED_METADATA_POLL", "30s")
	if err := execute(t.Context(), []string{"config-check"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, value string }{
		{"SKYFEED_ADSB_BASE_URL", "http://receiver.example.invalid/other"},
		{"SKYFEED_AGENT_SERVER_URL", "http://hub.example.invalid"},
		{"SKYFEED_AIRCRAFT_POLL", "5ms"},
		{"SKYFEED_METADATA_POLL", "20m"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if err := execute(t.Context(), []string{"config-check"}); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}
