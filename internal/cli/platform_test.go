package cli

import (
	"os"
	"runtime"
	"testing"

	"github.com/lczyk/assert"
)

func TestParseGoVersion(t *testing.T) {
	cases := []struct {
		in           string
		major, minor int
		ok           bool
	}{
		{"go1.27.1", 1, 27, true},
		{"go1.25.14", 1, 25, true},
		{"go1.27rc1", 1, 27, true},
		{"devel go1.28-abcdef", 1, 28, true},
		{"go1", 0, 0, false},
		{"garbage", 0, 0, false},
	}
	for _, c := range cases {
		major, minor, ok := parseGoVersion(c.in)
		assert.Equal(t, ok, c.ok, c.in)
		if ok {
			assert.Equal(t, major, c.major, c.in)
			assert.Equal(t, minor, c.minor, c.in)
		}
	}
}

func TestMergeGODEBUG(t *testing.T) {
	assert.Equal(t, mergeGODEBUG("", "x=1"), "x=1")
	assert.Equal(t, mergeGODEBUG("a=0", "x=1"), "a=0,x=1")
}

// The test binary is built with the running toolchain, so on darwin the gate
// must follow that toolchain's version; this exercises the buildinfo read path.
func TestCheckBinPlatformGatesOnToolchain(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("bin path unsupported here")
	}
	_, minor, ok := parseGoVersion(runtime.Version())
	assert.That(t, ok, runtime.Version())
	err := checkBinPlatform(os.Args[0])
	if runtime.GOOS == "darwin" && minor < minGoMinorDarwin {
		assert.Error(t, err, assert.AnyError)
	} else {
		assert.NoError(t, err)
	}
}
