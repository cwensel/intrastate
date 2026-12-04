package cmdbind

import (
	"strings"
	"testing"

	"github.com/cwensel/intrastate/internal/accessor"
	"github.com/cwensel/intrastate/internal/cli/usagelog"
	"github.com/cwensel/intrastate/internal/table"
)

// The usage log's switch and caller id are intrastate's own: a command
// accessor's child never inherits them, so a wrapper that itself calls
// intrastate cannot append to the caller's log under the caller's id.
func TestChildEnvCarriesNoUsageLogSwitch(t *testing.T) {
	t.Setenv(usagelog.EnvLog, "/tmp/usage.jsonl")
	t.Setenv(usagelog.EnvCaller, "run-7")

	env := childEnv(table.Accessor{Role: "state"}, "reader", accessor.CapRead)
	for _, kv := range env {
		if strings.HasPrefix(kv, "INTRASTATE_USAGE_") {
			t.Errorf("the child environment carries %q", kv)
		}
	}
}
