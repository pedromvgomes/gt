package tests

import (
	"os"
	"testing"

	"github.com/pedromvgomes/gt/v5/internal/sshalias"
)

// TestMain disables the SSH-config fallback by default so tests don't
// pick up the developer's real ~/.ssh/config. Tests that exercise the
// fallback set sshalias.ConfigPath explicitly.
func TestMain(m *testing.M) {
	sshalias.ConfigPath = os.DevNull
	os.Exit(m.Run())
}
