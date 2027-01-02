package harness

import (
	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
	"strconv"
)

// OpenCode2PrivateCommand reproduces --standalone with one preselected port.
// Seatbelt must know both ends of this private connection before launch.
// Both processes stay inside the same sandbox. Like upstream, generate a
// password per launch, check readiness on a private pipe, and hold the
// server's stdin lease only for the lifetime of the client.
func OpenCode2PrivateCommand(binary string, port int, resume string, args ...string) string {
	const script = `set -eu
bin=$1 port=$2 resume=$3
shift 3
url=http://127.0.0.1:$port
secret=$(/usr/bin/openssl rand -hex 32)
[[ ${#secret} == 64 ]] || exit 1
export OPENCODE_PASSWORD=$secret
coproc "$bin" serve --stdio --hostname 127.0.0.1 --port "$port"
server=$!
trap 'kill "$server" 2>/dev/null || true' EXIT
IFS= read -r -p -t 60 ready
[[ "$ready" == '{"url":"'${url}'"}' ]] || { echo "OpenCode 2 private server did not start on its assigned port" >&2; exit 1; }
if [[ -n "$resume" ]]; then
 "$bin" session export --server "$url" "$resume" >/dev/null
fi
"$bin" "$@" --server "$url"`
	cmd := "/bin/zsh -f -c " + clcommon.ShellQuoteArg(script) + " tclaude-opencode2"
	for _, arg := range append([]string{binary, strconv.Itoa(port), resume}, args...) {
		cmd += " " + clcommon.ShellQuoteArg(arg)
	}
	return cmd
}
