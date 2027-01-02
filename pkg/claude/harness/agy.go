package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	clcommon "github.com/tofutools/tclaude/pkg/claude/common"
)

const AgyName = "agy"

func init() {
	Register(&Harness{
		Name:                          AgyName,
		DisplayName:                   "Antigravity CLI",
		Experimental:                  true,
		Sandbox:                       agySandbox{},
		TclaudeLayerMode:              AgySandboxOff,
		ManualPaneOnly:                true,
		NoticeReady:                   agyNoticeReady,
		BackupUnavailableReason:       "Antigravity conversation storage and credential separation are not verified",
		Ask:                           agyAsk{},
		Models:                        agyAsk{},
		Spawn:                         agySpawner{},
		CheckVersion:                  checkAgyVersion,
		PinCheckedExecutable:          true,
		ResumeFullIDWithoutStore:      true,
		SeedsFirstTurn:                true,
		BuiltinOSSandboxAbsenceReason: "Antigravity terminal restrictions do not isolate the whole agent",
	})
}

// SessionCommandWrapper puts the entire preparation command inside the pane’s sandbox.
type SessionCommandWrapper func(argv []string) ([]string, error)

// LaunchSessionProvider creates a conversation or checks an exact resume
// before committing the session row. A wrapper error must abort the launch.
type LaunchSessionProvider interface {
	PrepareSession(ctx context.Context, binary, cwd, resume string, env []string, wrap SessionCommandWrapper) (string, error)
}

type agySpawner struct{}

func (agySpawner) Binary() string { return AgyName }

func (agySpawner) BuildCommand(spec SpawnSpec) string {
	id := spec.SessionID
	if spec.ResumeID != "" {
		id = spec.ResumeID
	}
	if !agyID(id) || spec.ExecutablePath == "" {
		return "exit 1"
	}
	quote := clcommon.ShellQuoteArg
	cmd := spec.EnvExports + spec.PreLaunchScript + quote(spec.ExecutablePath) + " --no-server --conversation " + quote(id)
	if spec.Model != "" {
		cmd += " --model " + quote(spec.Model)
	}
	if spec.InitialPrompt != "" {
		cmd += " " + quote("--prompt-interactive="+spec.InitialPrompt)
	}
	return cmd
}

func (agySpawner) PrepareSession(parent context.Context, binary, cwd, resume string, env []string, wrap SessionCommandWrapper) (string, error) {
	if !filepath.IsAbs(cwd) || !filepath.IsAbs(binary) || (resume != "" && !agyID(resume)) {
		return "", fmt.Errorf("agy requires an absolute executable and directory and a full resume ID")
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	argv := []string{binary, "acp", "--disable-telemetry"}
	if wrap != nil {
		var err error
		argv, err = wrap(argv)
		if err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Cancellation closes the protocol pipes below. CommandContext's
	// immediate SIGKILL would bypass the Linux supervisor's teardown.
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = cwd
	cmd.Env = append(env, "PWD="+cwd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	// Keep the child unreaped until after the group signal, so its PID
	// cannot be reused for another group. An MCP process can inherit the
	// pipes even if agy itself exits. Close them explicitly at the deadline.
	stop := context.AfterFunc(ctx, func() { _ = out.Close(); _ = in.Close() })
	defer func() {
		stop()
		if wrap != nil && runtime.GOOS == "linux" {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			fallback := time.AfterFunc(2*time.Second, func() { _ = cmd.Process.Kill() })
			_ = cmd.Wait()
			fallback.Stop()
			return
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	id, err := agyHandshake(in, io.LimitReader(out, 16<<20), cwd, resume)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return id, err
}

func agyHandshake(in io.Writer, out io.Reader, cwd, resume string) (string, error) {
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	method := "session/new"
	params := map[string]any{"cwd": cwd, "mcpServers": []string{}}
	if resume != "" {
		method = "session/load"
		params["sessionId"] = resume
	}
	for i, op := range []string{"initialize", method} {
		arg := params
		if i == 0 {
			arg = map[string]any{"protocolVersion": 1, "clientCapabilities": struct{}{}}
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": op, "params": arg}); err != nil {
			return "", err
		}
		for {
			var r struct {
				JSONRPC string
				Method  string
				ID      *int
				Error   *struct{ Code int }
				Result  *struct {
					SessionID         string
					ProtocolVersion   int
					AgentCapabilities struct{ LoadSession bool }
				}
			}
			if err := dec.Decode(&r); err != nil {
				return "", fmt.Errorf("agy %s: %w", op, err)
			}
			if r.Method != "" && r.ID == nil {
				continue
			}
			if r.JSONRPC != "2.0" || r.Method != "" || r.ID == nil || *r.ID != i+1 {
				return "", fmt.Errorf("unexpected agy response to %s", op)
			}
			if r.Error != nil {
				return "", fmt.Errorf("agy %s refused (ACP %d), check authentication and the conversation ID", op, r.Error.Code)
			}
			if r.Result == nil {
				return "", fmt.Errorf("missing agy result for %s", op)
			}
			if i == 0 {
				if r.Result.ProtocolVersion != 1 || !r.Result.AgentCapabilities.LoadSession {
					return "", fmt.Errorf("agy has no compatible session support")
				}
				break
			}
			id := r.Result.SessionID
			if resume != "" && id == "" {
				id = resume
			}
			if !agyID(id) || (resume != "" && resume != id) {
				return "", fmt.Errorf("invalid agy session identity")
			}
			return id, nil
		}
	}
	return "", fmt.Errorf("missing agy session")
}
