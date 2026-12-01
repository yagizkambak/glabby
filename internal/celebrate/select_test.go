package celebrate

import (
	"errors"
	"regexp"
	"slices"
	"testing"
)

const winPS = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`

func TestPowerShellScriptHasNoCmdlet(t *testing.T) {
	// A cmdlet (Verb-Noun) autoloads a module, possibly from the current directory.
	if m := regexp.MustCompile(`[A-Za-z]+-[A-Za-z]+`).FindString(psScript); m != "" {
		t.Errorf("psScript uses %s", m)
	}
}

func TestPlayerWindowsIsPinned(t *testing.T) {
	env := map[string]string{"SystemRoot": `C:\Windows`, "PSModulePath": `%evil%`}
	p := NewPlayer(func(k string) string { return env[k] }, "windows", func(n string) (string, error) { return n, nil }, false)
	if p == nil || p.dir != `C:\Windows\System32` || p.grace != psKillGrace {
		t.Fatalf("player = %+v", p)
	}
	want := `PSModulePath=C:\Windows\System32\WindowsPowerShell\v1.0\Modules`
	if !slices.Contains(p.env, want) || len(p.env) != 2 {
		t.Errorf("env = %v", p.env)
	}
}

func TestPlayerSelection(t *testing.T) {
	cases := []struct {
		name     string
		goos     string
		wsl      bool
		have     []string
		env      map[string]string
		wantPath string // empty: nil player
		wantArgs []string
	}{
		{"wsl", "linux", true, []string{"powershell.exe", "aplay"}, nil, "/bin/powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", psScript}},
		{"windows", "windows", false, []string{winPS}, map[string]string{"SystemRoot": `C:\Windows`}, winPS, []string{"-NoProfile", "-NonInteractive", "-Command", psScript}},
		{"windows without root", "windows", false, []string{winPS, "powershell"}, nil, "", nil},
		{"windows unc root", "windows", false, []string{`\\evil\share\System32\WindowsPowerShell\v1.0\powershell.exe`}, map[string]string{"SystemRoot": `\\evil\share`}, "", nil},
		{"windows no path lookup", "windows", false, []string{"powershell", "powershell.exe"}, map[string]string{"SystemRoot": `C:\Windows`}, "", nil},
		{"darwin", "darwin", false, []string{"afplay"}, nil, "/bin/afplay", nil},
		{"linux aplay", "linux", false, []string{"aplay", "paplay"}, nil, "/bin/aplay", []string{"-q", "-"}},
		{"linux only paplay", "linux", false, []string{"paplay"}, nil, "/bin/paplay", nil},
		{"linux none", "linux", false, nil, nil, "", nil},
		{"wsl without powershell", "linux", true, []string{"aplay"}, nil, "", nil},
		{"ssh connection", "darwin", false, []string{"afplay"}, map[string]string{"SSH_CONNECTION": "1 2 3 4"}, "", nil},
		{"ssh client", "linux", false, []string{"aplay"}, map[string]string{"SSH_CLIENT": "1 2 3"}, "", nil},
		{"ssh tty", "linux", false, []string{"aplay"}, map[string]string{"SSH_TTY": "/dev/pts/1"}, "", nil},
	}
	for _, c := range cases {
		p := NewPlayer(func(k string) string { return c.env[k] }, c.goos, lookIn(c.have), c.wsl)
		if c.wantPath == "" {
			if p != nil {
				t.Errorf("%s: want nil player, got %q", c.name, p.path)
			}
			continue
		}
		if p == nil || p.path != c.wantPath || !slices.Equal(p.args, c.wantArgs) {
			t.Errorf("%s: got %+v, want %s %v", c.name, p, c.wantPath, c.wantArgs)
		}
	}
}

func TestPlayerRelativePathRefused(t *testing.T) {
	p := NewPlayer(func(string) string { return "" }, "darwin", func(string) (string, error) { return "afplay", nil }, false)
	if p != nil {
		t.Fatal("a relative lookPath result must not be run")
	}
}

func TestPlayerNilReceiver(t *testing.T) {
	var p *Player
	if err := p.Play(t.Context(), Hallelujah()); err != nil {
		t.Fatalf("nil Play = %v", err)
	}
	p.Close()
}

func TestPlayerTooLong(t *testing.T) {
	p := &Player{path: "/nonexistent"}
	long := Melody{bpm: 60, steps: []step{{"A4", 11}}}
	if err := p.Play(t.Context(), long); !errors.Is(err, ErrTooLong) {
		t.Fatalf("Play = %v, want ErrTooLong", err)
	}
}

func TestPlayerEmptyEnvDoesNotInherit(t *testing.T) {
	// A nil Env would make exec inherit ours, token included.
	if env := minimalEnv(func(string) string { return "" }); env == nil {
		t.Fatal("empty environment must be a non-nil slice")
	}
}

// lookIn finds only the names in have: an absolute Windows path as it is, the
// others under /bin.
func lookIn(have []string) func(string) (string, error) {
	return func(name string) (string, error) {
		switch {
		case !slices.Contains(have, name):
			return "", errors.New("not found")
		case name == winPS:
			return name, nil
		}
		return "/bin/" + name, nil
	}
}
