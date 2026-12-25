package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMaskSettings: mask_settings reads on when no line names it (a v0.3.0 file keeps the mask the fix is for), an
// instance takes the file's value unless it names its own, and a value other than on or off is refused.
func TestMaskSettings(t *testing.T) {
	base := "repository:\n  dsn: env:REPO\n"
	two := "instances:\n  - name: a\n    dsn: env:A\n  - name: b\n    dsn: env:B\n"
	for _, c := range []struct {
		body       string
		file, a, b string
		ok         bool
	}{
		{base + two, "on", "on", "on", true},
		{base + "mask_settings: off\n" + two, "off", "off", "off", true},
		{base + "mask_settings: off\n" + "instances:\n  - name: a\n    dsn: env:A\n    mask_settings: on\n  - name: b\n    dsn: env:B\n", "off", "on", "off", true},
		{base + "mask_settings: maybe\n" + two, "", "", "", false},
		{base + "instances:\n  - name: a\n    dsn: env:A\n    mask_settings: yes\n", "", "", "", false},
	} {
		p := filepath.Join(t.TempDir(), "c.yaml")
		if err := os.WriteFile(p, []byte(c.body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(p)
		if (err == nil) != c.ok {
			t.Errorf("MASKSETTINGS %q: err=%v, want ok=%v", c.body, err, c.ok)
			continue
		}
		if err != nil {
			continue
		}
		if cfg.MaskSettings != c.file || cfg.Instances[0].MaskSettings != c.a || cfg.Instances[1].MaskSettings != c.b {
			t.Errorf("MASKSETTINGS %q: file %q, a %q, b %q (want %q, %q, %q)", c.body, cfg.MaskSettings,
				cfg.Instances[0].MaskSettings, cfg.Instances[1].MaskSettings, c.file, c.a, c.b)
		}
	}
}
