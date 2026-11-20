// Command ops-agent runs the chat-ops incident demo offline: flow.Route
// dispatches the incident over the operator's intent, a scripted model
// drives the governed conversation over the fixture cluster read, a
// bounded read-only host command and a deferred effect-capped untrusted
// runbook tool, the restart suspends until a second principal approves
// the resume, the live kill switch rides the flags control, and the
// incident trail is reconstructed from the audit log. The explain
// subcommand prints the resolved ops_agent configuration. No cluster, no
// MCP client, no network, no API keys.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

// Run serves one ops-agent invocation: the incident demo by default, the
// resolved flow configuration for the explain subcommand.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "explain" {
		return runExplain(stdout)
	}
	return demo(ctx, stdout)
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "explain" && isTerminal(os.Stdout) {
		var buf bytes.Buffer
		if err := Run(context.Background(), args, &buf, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "ops-agent:", err)
			os.Exit(1)
		}
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, buf.Bytes(), "", "  "); err == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Print(buf.String())
		}
		return
	}
	if err := Run(context.Background(), args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "ops-agent:", err)
		os.Exit(1)
	}
}

// isTerminal reports whether w is a character device such as an
// interactive terminal.
func isTerminal(w *os.File) bool {
	st, err := w.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// runExplain prints the resolved configuration of the ops_agent flow
// exactly as std.ExplainHandler serves it: no provider call runs and no
// run budget is spent. The output is JSON when stdout is not a terminal.
func runExplain(w io.Writer) error {
	inc, err := newIncident()
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explain?flow=ops_agent", nil)
	std.ExplainHandler(inc.stack).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("explain: status %d: %s", rec.Code, rec.Body.String())
	}
	_, err = w.Write(rec.Body.Bytes())
	return err
}

// demo plays one incident: the restart intent routes the operator's
// request to the approval-gated leg, the scripted model runs the reads
// and asks for the restart, the approver's resume executes it, and the
// audit log reconstructs the decision trail.
func demo(ctx context.Context, w io.Writer) error {
	inc, err := newIncident()
	if err != nil {
		return err
	}
	sendCtx := types.WithPrincipal(ctx, opsPrincipal())
	out, err := inc.route.Invoke(sendCtx, restartRequest)
	if err != nil {
		return fmt.Errorf("dispatch: %w", err)
	}
	_, _ = fmt.Fprintln(w, out.Text)

	resumeCtx := types.WithPrincipal(ctx, approverPrincipal())
	for ev, err := range inc.conv.Resume(resumeCtx, out.Token, gohan.Approve()) {
		if err != nil {
			return fmt.Errorf("resume: %w", err)
		}
		if d, ok := ev.(types.TextDelta); ok {
			_, _ = fmt.Fprint(w, d.Delta)
		}
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintf(w, "restart executed %d time after approval\n", inc.restarts())

	trail, err := stores.Reconstruct(sendCtx, inc.audit, inc.sessions, sessionID)
	if err != nil {
		return fmt.Errorf("reconstruct: %w", err)
	}
	_, _ = fmt.Fprintf(w, "trail for %s, owner %s/%s:\n", trail.SessionID, trail.Owner.Tenant, trail.Owner.Subject)
	for _, r := range trail.Records {
		word := r.Rec.Decision
		if r.Rec.Kind == stores.AuditApproval {
			word = r.Rec.Verdict + " by " + r.Rec.Approver
		}
		_, _ = fmt.Fprintf(w, "  #%d %s %s %s\n", r.Seq, r.Rec.Kind, r.Rec.Tool, word)
	}
	return nil
}
