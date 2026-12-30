package web

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hwwadmin/yomi-boot/config"
)

func TestHTTPListenAddr(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, want string
	}{
		{"omitted", `http: {port: 8900}`, ":8900"},
		{"empty", `http: {host: "", port: 8900}`, ":8900"},
		{"ipv4", `http: {host: 127.0.0.1, port: 8900}`, "127.0.0.1:8900"},
		{"ipv6", `http: {host: "::1", port: 8901}`, "[::1]:8901"},
		{"hostname", `http: {host: localhost, port: 8901}`, "localhost:8901"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			var cfg BootConfig
			if err := config.Load(path, config.Bind(SectionKey, &cfg)); err != nil {
				t.Fatal(err)
			}
			listener, err := NewListener(cfg.ToConfig(), Routing{})
			if err != nil {
				t.Fatal(err)
			}
			if got := listener.Server.Addr; got != tc.want {
				t.Fatalf("Server.Addr = %q, want %q", got, tc.want)
			}
		})
	}
}
