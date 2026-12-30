// Package mcphost implements the version-bound market lifecycle. The durable
// desired transition is stored with its audit record. River executes it outside
// the transaction and only a matching revision may publish the result.
package mcphost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/riverqueue/river"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

var ErrDisabled = errors.New("MCP runner not configured")

type View struct {
	Configured bool       `json:"configured"`
	Eligible   bool       `json:"eligible"`
	Reason     string     `json:"reason"`
	VersionID  string     `json:"versionId"`
	Version    string     `json:"version"`
	Transport  string     `json:"transport"`
	Status     string     `json:"status"`
	Revision   int64      `json:"revision"`
	Runtime    string     `json:"runtime"`
	Entrypoint string     `json:"entrypoint"`
	Tools      []string   `json:"tools"`
	Message    string     `json:"message"`
	UpdatedAt  *time.Time `json:"updatedAt,omitempty"`
}
type Change struct {
	VersionID  string `json:"versionId"`
	Revision   int64  `json:"revision"`
	Runtime    string `json:"runtime"`
	Entrypoint string `json:"entrypoint"`
}
type State struct {
	View
	Declared          []registry.Tool
	Spec              mcpnode.Spec
	BundleKey, Action string
}

func (s State) Transition(action string, in Change) (string, error) {
	if !s.Eligible || in.VersionID != s.VersionID || in.Revision != s.Revision {
		return "", registry.ErrConflict
	}
	if action != "deploy" && (in.Runtime != "" || in.Entrypoint != "") {
		return "", registry.ErrInvalid
	}
	switch action {
	case "deploy":
		if !mcpnode.ValidEntry(in.Runtime, in.Entrypoint) {
			return "", registry.ErrInvalid
		}
		if s.Status == "none" || s.Status == "failed" {
			return "deploying", nil
		}
	case "stop":
		if s.Status == "running" || s.Status == "failed" {
			return "stopping", nil
		}
	case "start":
		if s.Status == "stopped" {
			return "starting", nil
		}
	case "restart":
		if s.Status == "running" {
			return "starting", nil
		}
	case "remove":
		if s.Status == "running" || s.Status == "stopped" || s.Status == "failed" {
			return "removing", nil
		}
	default:
		return "", registry.ErrInvalid
	}
	return "", registry.ErrConflict
}

type Store interface {
	Get(context.Context, string, string) (State, error)
	Change(context.Context, string, string, string, Change) error
	Pending(context.Context) ([]Job, error)
	Load(context.Context, Job) (State, error)
	Finish(context.Context, Job, string, string) error
}
type Bundles interface {
	Get(context.Context, string) (io.ReadCloser, error)
}
type Service struct {
	Store   Store
	Node    mcpnode.Node
	Bundles Bundles
}

func (s *Service) View(ctx context.Context, user, slug string) (View, error) {
	st, err := s.Store.Get(ctx, user, slug)
	if err != nil {
		return View{}, err
	}
	st.Configured = s.Node != nil
	if st.Configured && st.Status == "running" {
		op, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		res, err := s.Node.Request(op, "status", st.Spec, nil)
		if err != nil {
			st.Message = "运行节点暂时无法连接，请检查节点和通信配置"
			return st.View, nil
		}
		if !res.Running {
			err = s.Store.Finish(ctx, Job{st.VersionID, st.Revision}, "failed", "容器已退出，请检查入口和运行环境后重新部署")
			if err != nil {
				return View{}, err
			}
			st, err = s.Store.Get(ctx, user, slug)
			if err != nil {
				return View{}, err
			}
			st.Configured = true
		}
	}
	return st.View, nil
}
func (s *Service) Change(ctx context.Context, user, slug, action string, in Change) error {
	if s.Node == nil {
		if _, err := s.Store.Get(ctx, user, slug); err != nil {
			return err
		}
		return ErrDisabled
	}
	return s.Store.Change(ctx, user, slug, action, in)
}

const Queue = "mcp_runtime"

type Job struct {
	VersionID string `json:"versionId"`
	Revision  int64  `json:"revision"`
}

func (Job) Kind() string { return "mcp_runtime_v1" }
func (Job) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type Worker struct {
	river.WorkerDefaults[Job]
	Service *Service
}

func (*Worker) Timeout(*river.Job[Job]) time.Duration { return 5 * time.Minute }
func (w *Worker) Work(ctx context.Context, j *river.Job[Job]) error {
	return w.Service.Execute(ctx, j.Args)
}

// Scan a durable outbox. A crash after commit but before enqueue cannot drop
// requests. SQL revisions and unique River jobs collapse concurrent scans.
func (s *Service) Dispatch(ctx context.Context, enqueue func(context.Context, Job) error) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := s.DispatchOnce(ctx, enqueue)
		if err != nil && ctx.Err() == nil {
			slog.Warn("MCP runtime dispatch unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) DispatchOnce(ctx context.Context, enqueue func(context.Context, Job) error) error {
	jobs, err := s.Store.Pending(ctx)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := enqueue(ctx, j); err != nil {
			return err
		}
	}
	return nil
}

func matches(want []registry.Tool, got []mcpnode.Tool) bool {
	available := make(map[string]map[string]any, len(got))
	for _, t := range got {
		var schema map[string]any
		if t.Name == "" || available[t.Name] != nil || json.Unmarshal(t.InputSchema, &schema) != nil || schema["type"] != "object" {
			return false
		}
		available[t.Name] = schema
	}
	for _, tool := range want {
		var schema map[string]any
		if json.Unmarshal(tool.InputSchema, &schema) != nil || schema == nil || !reflect.DeepEqual(schema, available[tool.Name]) {
			return false
		}
	}
	// Additional discovered tools are never published or automatically granted.
	return len(want) > 0
}
func (s *Service) Execute(ctx context.Context, j Job) error {
	st, err := s.Store.Load(ctx, j)
	if errors.Is(err, registry.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var body io.ReadCloser
	if st.Action == "deploy" {
		body, err = s.Bundles.Get(ctx, st.BundleKey)
		if err != nil {
			return s.Store.Finish(ctx, j, "failed", "读取程序包失败，请检查对象存储")
		}
		defer body.Close()
	}
	res, err := s.Node.Request(ctx, st.Action, st.Spec, body)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		reason := map[string]string{"bundle": "ZIP 校验失败，请核对包摘要、目录和启动文件", "invalid": "运行参数不受支持，请检查镜像和入口", "stopped": "容器不存在或已退出，请重新部署", "probe": "无法列出 MCP 工具，请检查入口、协议和依赖", "conflict": "实例标识或部署配置冲突", "engine": "容器操作失败，请检查本地镜像、Docker 权限和磁盘空间"}[res.Code]
		if reason == "" {
			reason = "运行节点不可用，请检查连接和认证配置"
		}
		return s.Store.Finish(ctx, j, "failed", reason)
	}
	switch st.Action {
	case "remove":
		return s.Store.Finish(ctx, j, "none", "")
	case "stop":
		return s.Store.Finish(ctx, j, "stopped", "")
	}
	if !res.Running || !matches(st.Declared, res.Tools) {
		_, stopErr := s.Node.Request(ctx, "stop", st.Spec, nil)
		reason := "工具名或输入 Schema 与市场登记不符，已拒绝提供服务"
		if stopErr != nil {
			reason += "，请检查容器是否已停止"
		}
		return s.Store.Finish(ctx, j, "failed", reason)
	}
	return s.Store.Finish(ctx, j, "running", "已核验工具 "+strings.Join(st.Tools, "、"))
}
