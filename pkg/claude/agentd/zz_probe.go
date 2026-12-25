package agentd

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Temporary probe, never merged.
var zzNotes struct {
	sync.Mutex
	lines []string
}

func zzNote(s string) {
	zzNotes.Lock()
	defer zzNotes.Unlock()
	zzNotes.lines = append(zzNotes.lines, s)
}

func ZZNotes() string {
	zzNotes.Lock()
	defer zzNotes.Unlock()
	return strings.Join(zzNotes.lines, "\n")
}

// zzWatchPipes names the processes holding this process's pipes when the
// command's process is gone and its Run has not returned 500 ms later.
func zzWatchPipes(pid int) func() {
	done := make(chan struct{})
	go func() {
		var gone time.Time
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
			}
			if syscall.Kill(pid, 0) == nil {
				continue
			}
			if gone.IsZero() {
				gone = time.Now()
			}
			if time.Since(gone) > 500*time.Millisecond {
				zzNote(fmt.Sprintf("pid %d gone, Run still waiting; pipe holders:\n%s", pid, zzHolders()))
				return
			}
		}
	}()
	return func() { close(done) }
}

var zzPipe = regexp.MustCompile(`(0x[0-9a-f]+).*->(0x[0-9a-f]+)`)

func zzHolders() string {
	out, err := exec.Command("/usr/sbin/lsof", "-nP", "-w", "-u", fmt.Sprint(os.Getuid())).Output()
	self := fmt.Sprint(os.Getpid())
	peers := map[string]bool{}
	var other [][]string
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.Fields(line)
		m := zzPipe.FindStringSubmatch(line)
		if len(f) < 4 || m == nil || !strings.Contains(line, "PIPE") {
			continue
		}
		if f[1] == self {
			peers[m[2]] = true
			continue
		}
		other = append(other, []string{f[0], f[1], f[3], m[1]})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "self=%s lsofErr=%v selfPipes=%d\n", self, err, len(peers))
	for _, o := range other {
		if peers[o[3]] {
			ps, _ := exec.Command("/bin/ps", "-o", "ppid=,pgid=,etime=,comm=", "-p", o[1]).Output()
			fmt.Fprintf(&b, "  holder %s pid=%s fd=%s ps=%s\n", o[0], o[1], o[2], strings.TrimSpace(string(ps)))
		}
	}
	return b.String()
}
