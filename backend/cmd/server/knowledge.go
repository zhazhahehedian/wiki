package main

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/zenith-wang/it-wiki/backend/internal/config"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	httpx "github.com/zenith-wang/it-wiki/backend/internal/http"
	"github.com/zenith-wang/it-wiki/backend/internal/infra/embedder"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func resolveKnowledgePublicBaseURL(explicit, redirectURL, frontendOrigin string) (string, error) {
	if raw := strings.TrimSpace(explicit); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", fmt.Errorf("invalid KNOWLEDGE_PUBLIC_BASE_URL")
		}
		return strings.TrimRight(u.String(), "/"), nil
	}
	for _, fallback := range []string{redirectURL, frontendOrigin} {
		raw := strings.TrimSpace(fallback)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil {
			return u.Scheme + "://" + u.Host, nil
		}
	}
	return "", nil
}

func parseKnowledgeImageURLTTL(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return knowledge.DefaultImageURLTTL, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < knowledge.MinImageURLTTL || d > knowledge.MaxImageURLTTL {
		return 0, fmt.Errorf("invalid KNOWLEDGE_IMAGE_URL_TTL (allowed %s to %s)", knowledge.MinImageURLTTL, knowledge.MaxImageURLTTL)
	}
	return d, nil
}

func buildKnowledgeJudge() (*knowledge.JudgeModel, error) {
	concurrency := 4
	if raw := os.Getenv("KNOWLEDGE_JUDGE_CONCURRENCY"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 8 {
			return nil, fmt.Errorf("invalid KNOWLEDGE_JUDGE_CONCURRENCY (allowed 1 to 8)")
		}
		concurrency = v
	}
	base, key, model := os.Getenv("KNOWLEDGE_JUDGE_BASE_URL"), os.Getenv("KNOWLEDGE_JUDGE_API_KEY"), os.Getenv("KNOWLEDGE_JUDGE_MODEL")
	if base == "" && key == "" && model == "" {
		return nil, nil
	}
	judge, err := knowledge.NewJudgeModel(base, key, model, concurrency)
	if err != nil {
		return nil, fmt.Errorf("knowledge requires complete valid KNOWLEDGE_JUDGE configuration")
	}
	return judge, nil
}

// buildKnowledge validates all knowledge configuration. Without platform
// embedding configuration the knowledge service is not wired at all and both
// returned values are nil.
func buildKnowledge(pool *pgxpool.Pool, storage ports.ObjectStorage, cfg *config.Config, traffic knowledgeTraffic) (*httpx.KnowledgeHandler, *river.Client[pgx.Tx], error) {
	model, base, key := os.Getenv("EMBEDDING_MODEL"), os.Getenv("EMBEDDING_BASE_URL"), os.Getenv("EMBEDDING_API_KEY")
	configured := model != "" || base != "" || key != ""
	dim := 0
	if configured {
		var e error
		dim, e = strconv.Atoi(os.Getenv("EMBEDDING_DIM"))
		if e != nil || dim < 1 || dim > 16000 || model == "" || base == "" || key == "" {
			return nil, nil, fmt.Errorf("knowledge requires complete platform EMBEDDING configuration")
		}
	}
	min := float32(0.5)
	if raw := os.Getenv("KNOWLEDGE_MIN_SCORE"); raw != "" {
		v, e := strconv.ParseFloat(raw, 32)
		if e != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return nil, nil, fmt.Errorf("invalid KNOWLEDGE_MIN_SCORE")
		}
		min = float32(v)
	}
	var optimizer knowledge.QueryOptimizer
	optBase, optKey, optModel := os.Getenv("KNOWLEDGE_OPTIMIZER_BASE_URL"), os.Getenv("KNOWLEDGE_OPTIMIZER_API_KEY"), os.Getenv("KNOWLEDGE_OPTIMIZER_MODEL")
	if optBase != "" || optKey != "" || optModel != "" {
		o, err := knowledge.NewModelOptimizer(optBase, optKey, optModel)
		if err != nil {
			return nil, nil, fmt.Errorf("knowledge requires complete valid KNOWLEDGE_OPTIMIZER configuration")
		}
		optimizer = o
	}
	judge, err := buildKnowledgeJudge()
	if err != nil {
		return nil, nil, err
	}
	var vision knowledge.ImageDescriber
	visionBase, visionKey, visionModel := os.Getenv("KNOWLEDGE_VISION_BASE_URL"), os.Getenv("KNOWLEDGE_VISION_API_KEY"), os.Getenv("KNOWLEDGE_VISION_MODEL")
	if visionBase != "" || visionKey != "" || visionModel != "" {
		v, err := knowledge.NewModelVision(visionBase, visionKey, visionModel)
		if err != nil {
			return nil, nil, fmt.Errorf("knowledge requires complete valid KNOWLEDGE_VISION configuration")
		}
		vision = v
	}
	redirectURL, frontendOrigin, oauthKey := "", "", ""
	if cfg != nil {
		redirectURL, frontendOrigin, oauthKey = cfg.FeishuRedirectURL, cfg.FrontendOrigin, cfg.OAuthEncryptionKey
	}
	publicBaseURL, err := resolveKnowledgePublicBaseURL(os.Getenv("KNOWLEDGE_PUBLIC_BASE_URL"), redirectURL, frontendOrigin)
	if err != nil {
		return nil, nil, err
	}
	imageURLTTL, err := parseKnowledgeImageURLTTL(os.Getenv("KNOWLEDGE_IMAGE_URL_TTL"))
	if err != nil {
		return nil, nil, err
	}
	signingSecret := strings.TrimSpace(os.Getenv("KNOWLEDGE_IMAGE_SIGNING_KEY"))
	if signingSecret == "" {
		signingSecret = oauthKey
	}
	if !configured {
		return nil, nil, nil
	}
	var embedding ports.Embedder
	embedConfig := embedder.Config{BaseURL: strings.TrimRight(base, "/"), APIKey: key, Model: model, Dim: dim}
	switch os.Getenv("EMBEDDING_PROVIDER") {
	case "", "openai":
		embedding = embedder.New(embedConfig)
	case "dashscope":
		var err error
		embedding, err = embedder.NewDashScope(embedConfig)
		if err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, fmt.Errorf("unsupported EMBEDDING_PROVIDER")
	}
	var actual string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if e := pool.QueryRow(ctx, `SELECT format_type(atttypid,atttypmod) FROM pg_attribute WHERE attrelid='knowledge_chunks'::regclass AND attname='embedding'`).Scan(&actual); e != nil {
		return nil, nil, fmt.Errorf("knowledge vector schema unavailable")
	}
	if actual != fmt.Sprintf("vector(%d)", dim) {
		return nil, nil, fmt.Errorf("knowledge embedding dimension differs from schema; explicit rebuild migration required")
	}
	// The worker needs the service and the repository needs the River client,
	// so the client is captured by the enqueue closure after construction.
	var rc *river.Client[pgx.Tx]
	r := repo.NewKnowledgeRepository(pool, func(ctx context.Context, tx pgx.Tx, id string) error {
		_, e := rc.InsertTx(ctx, tx, knowledge.Job{VersionID: id, RequestID: logx.RequestID(ctx)}, nil)
		return e
	})
	s := knowledge.New(r, storage, embedding, min)
	traffic.configure(s)
	s.Optimizer = optimizer
	s.OptimizerModel = optModel
	s.Judge = judge
	s.Vision = vision
	s.PublicBaseURL = publicBaseURL
	s.ImageSigningKey = knowledge.DeriveImageSigningKey(signingSecret)
	s.ImageURLTTL = imageURLTTL
	workers := river.NewWorkers()
	river.AddWorker(workers, &knowledge.Worker{Service: s})
	river.AddWorker(workers, &knowledge.EvalWorker{Service: s})
	rc, e := river.NewClient(riverpgxv5.New(pool), &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{knowledge.Queue: {MaxWorkers: 4}, knowledge.EvalQueue: {MaxWorkers: 2}}})
	if e != nil {
		return nil, nil, e
	}
	r.EvalQueue = rc
	return httpx.NewKnowledgeHandler(s), rc, nil
}
