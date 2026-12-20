package tool

import (
	"runtime"
	"testing"
)

func TestHomePatternSkipsRootsAndUnknownHomes(t *testing.T) {
	homes := []string{"", "/", `C:\`, "C:", "c:/", ".", "ab", `Users\x`}
	if runtime.GOOS != "windows" {
		// Unix allows any bytes in HOME; Windows turns them into valid UTF-16.
		homes = append(homes, "/home/jos\xe9")
	}
	for _, home := range homes {
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		if got := homePattern(); got != nil {
			t.Errorf("home %q gives pattern %s", home, got)
		}
	}
}
