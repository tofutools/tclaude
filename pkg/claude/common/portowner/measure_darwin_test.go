package portowner

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// Temporary: counts why the strict check says no while children that hold the
// listener come and go. Fails on purpose, to print.
func TestMeasureStrictCheck(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	shared, err := listener.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	out := ""
	for _, life := range []string{"none", "0", "0.005", "0.02", "0.05"} {
		stop, done := make(chan struct{}), make(chan struct{})
		for range 4 {
			go func() {
				defer func() { done <- struct{}{} }()
				for life != "none" {
					select {
					case <-stop:
						return
					default:
						c := exec.Command("/bin/sleep", life)
						c.ExtraFiles = []*os.File{shared}
						_ = c.Run()
					}
				}
			}()
		}
		var lsofErr, psErr, withChild, unplaced int
		began := time.Now()
		for range 60 {
			owners, ok := loopbackListenerPIDs(port)
			if !ok {
				lsofErr++
				continue
			}
			parents, ok := processParents()
			if !ok {
				psErr++
				continue
			}
			if len(owners) > 1 {
				withChild++
			}
			for owner := range owners {
				if !descendsFrom(owner, os.Getpid(), parents) {
					unplaced++
					break
				}
			}
		}
		took := time.Since(began) / 60
		raw, rawErr := exec.Command("lsof", "-nP", "-iTCP@127.0.0.1:"+strconv.Itoa(port), "-sTCP:LISTEN", "-FpR").Output()
		close(stop)
		for range 4 {
			<-done
		}
		out += fmt.Sprintf("life %s: lsofErr %d psErr %d withChild %d unplaced %d of 60, %s each; me %d, -FpR %q %v\n",
			life, lsofErr, psErr, withChild, unplaced, took, os.Getpid(), raw, rawErr)
	}
	t.Fatal("MEASURED\n" + out)
}
