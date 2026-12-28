package main

import (
	"os"

	"strings"
	"testing"
)

func TestTunnelSocketPackaging(t *testing.T) {
	config, err := os.ReadFile("../../../.goreleaser.yml")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot("../linux")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	for _, name := range []string{"install", "remove", "qurl-paths", "qurl-paths.socket", "qurl-paths.service", "qurl-paths@.service"} {
		data, err := dir.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(config), "apps/cli/linux/"+name+"\n") {
			t.Errorf("package missing %s", name)
		}
		if name == "qurl-paths@.service" {
			for _, required := range []string{"StandardInput=socket", "NetworkNamespacePath=/run/netns/qurl-paths", "DynamicUser=yes", "ExecStart=/usr/bin/qurl __tunnel-socket"} {
				if !strings.Contains(string(data), required+"\n") {
					t.Errorf("worker missing %s", required)
				}
			}
		}
	}
}
