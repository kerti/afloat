package config

import "testing"

// healthcheck runs where DATABASE_URL may not be set, and must still agree
// with what serve listens on.
func TestLoadPortNeedsNoDatabaseURL(t *testing.T) {
	setEnv(t, nil)
	port, err := LoadPort()
	if err != nil {
		t.Fatalf("LoadPort with nothing set: %v", err)
	}
	if port != 16703 {
		t.Errorf("port = %d, want 16703", port)
	}
}

func TestLoadPortDefaultMatchesLoad(t *testing.T) {
	setEnv(t, map[string]string{"DATABASE_URL": "postgres://x/y"})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	port, err := LoadPort()
	if err != nil {
		t.Fatalf("LoadPort: %v", err)
	}
	if port != cfg.Port {
		t.Errorf("LoadPort default %d differs from Load's %d: the two tags have drifted", port, cfg.Port)
	}
}

func TestLoadPortReadsPORT(t *testing.T) {
	setEnv(t, map[string]string{"PORT": "5555"})
	port, err := LoadPort()
	if err != nil || port != 5555 {
		t.Errorf("LoadPort = %d, %v; want 5555", port, err)
	}
}

// A set-but-empty PORT means the default, as it does for Load (env's envDefault).
func TestLoadPortBlankIsTheDefault(t *testing.T) {
	setEnv(t, map[string]string{"PORT": ""})
	port, err := LoadPort()
	if err != nil || port != 16703 {
		t.Errorf("LoadPort = %d, %v; want 16703", port, err)
	}
}

func TestLoadPortRejectsWhatLoadRejects(t *testing.T) {
	for _, v := range []string{"0", "-1", "65536", "70000", "http", "80.5"} {
		t.Run(v, func(t *testing.T) {
			setEnv(t, map[string]string{"PORT": v})
			if port, err := LoadPort(); err == nil {
				t.Errorf("LoadPort accepted PORT=%s as %d", v, port)
			}
			setEnv(t, map[string]string{"PORT": v, "DATABASE_URL": "postgres://x/y"})
			if _, err := Load(); err == nil {
				t.Errorf("Load accepted PORT=%s, so LoadPort and Load disagree", v)
			}
		})
	}
}
