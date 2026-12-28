package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/tofutools/tclaude/pkg/claude/agentwire"
	"github.com/tofutools/tclaude/pkg/claude/common/agentbundle"
	"github.com/tofutools/tclaude/pkg/claude/common/config"
	"github.com/tofutools/tclaude/pkg/federation/bundletransfer"
)

func localAgentBundleLimit() int64 {
	cfg, err := config.Load()
	if err == nil && cfg.Federation != nil && cfg.Federation.AgentTransferMaxBytes > 0 {
		return cfg.Federation.AgentTransferMaxBytes
	}
	return agentbundle.MaxBytes
}

func downloadAgentArchive(path string, f *os.File) error {
	ctx, cancel := context.WithTimeout(context.Background(), bundletransfer.DefaultTTL)
	defer cancel()
	body, err := DaemonStreamGet(ctx, path)
	if err != nil {
		return err
	}
	defer body.Close()
	limit := localAgentBundleLimit()
	n, err := io.Copy(f, io.LimitReader(body, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("archive exceeds federation.agent_transfer_max_bytes=%d; raise that node setting", limit)
	}
	return nil
}
func uploadAgentArchive(path string, f *os.File, out any) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, "http://_"+path, f)
	if err != nil {
		return err
	}
	req.ContentLength = st.Size()
	req.GetBody = func() (io.ReadCloser, error) { return os.Open(f.Name()) }
	agentwire.AttachCallerIdentity(req)
	req.Header.Set("Content-Type", "application/zip")
	client := agentwire.HttpClientWithTimeout(bundletransfer.DefaultTTL)
	policy, err := agentwire.RetryPolicyForRequest(client, req, cliStderr)
	if err != nil {
		return err
	}
	resp, err := agentwire.DoDaemonRequest(client, req, cliStderr, policy)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := agentwire.DaemonResponseBytes(resp)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return agentwire.DecodeDaemonError(resp.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}
