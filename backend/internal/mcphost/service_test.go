package mcphost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

const skuSchema = `{"type":"object","required":["sku"],"properties":{"sku":{"type":"string"}}}`

type serviceFixture struct {
	Store
	state  State
	tools  []mcpnode.Tool
	calls  []string
	status string
}

func (f *serviceFixture) Load(context.Context, Job) (State, error) { return f.state, nil }
func (f *serviceFixture) Finish(_ context.Context, _ Job, status, _ string) error {
	f.status = status
	return nil
}
func (f *serviceFixture) Request(_ context.Context, action string, _ mcpnode.Spec, _ io.Reader) (mcpnode.Result, error) {
	f.calls = append(f.calls, action)
	return mcpnode.Result{Running: true, Tools: f.tools}, nil
}

func TestVerifyDeclaredToolsBeforeRunning(t *testing.T) {
	stock := mcpnode.Tool{Name: "stock", InputSchema: json.RawMessage(`{"required":["sku"],"properties":{"sku":{"type":"string"}}, "type":"object"}`)}
	extra := mcpnode.Tool{Name: "extra", InputSchema: json.RawMessage(`{"type":"object"}`)}
	for _, tt := range []struct {
		name  string
		tools []mcpnode.Tool
		want  string
	}{
		{"extra not published", []mcpnode.Tool{stock, extra}, "running"},
		{"missing", []mcpnode.Tool{extra}, "failed"},
		{"duplicate", []mcpnode.Tool{stock, stock}, "failed"},
		{"wrong arguments", []mcpnode.Tool{{Name: "stock", InputSchema: extra.InputSchema}}, "failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &serviceFixture{state: State{Action: "start", Declared: []registry.Tool{{Name: "stock", InputSchema: json.RawMessage(skuSchema)}}}, tools: tt.tools}
			s := Service{Store: f, Node: f}
			if err := s.Execute(t.Context(), Job{}); err != nil || f.status != tt.want {
				t.Fatal(err, f.status)
			}
			if tt.want == "failed" && (len(f.calls) != 2 || f.calls[1] != "stop") {
				t.Fatal("mismatch must stop container")
			}
		})
	}
}

func TestTransitionRequiresCurrentVersionAndRevision(t *testing.T) {
	s := State{View: View{Eligible: true, VersionID: "v1", Revision: 3, Status: "running"}}
	for _, in := range []Change{{VersionID: "v1", Revision: 2}, {VersionID: "v2", Revision: 3}} {
		if _, e := s.Transition("stop", in); !errors.Is(e, registry.ErrConflict) {
			t.Fatal(e)
		}
	}
	if _, e := s.Transition("restart", Change{VersionID: "v1", Revision: 3, Entrypoint: "new"}); !errors.Is(e, registry.ErrInvalid) {
		t.Fatal(e)
	}
}
