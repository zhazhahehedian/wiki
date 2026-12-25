package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

// Cases imported from the CLI fixtures use human-readable IDs and short field
// names. Stored case IDs are server-assigned UUIDs and scoped to one suite.
type evalCaseInput struct {
	k.EvalCase
	Title    string   `json:"title"`
	Evidence []string `json:"evidence"`
	Line     int32    `json:"line"`
	First    bool     `json:"first"`
	Order    *int32   `json:"sort_order"`
}

func readEvalSuite(w http.ResponseWriter, r *http.Request) (k.EvalSuiteInput, bool) {
	var body struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Cases       []evalCaseInput `json:"cases"`
	}
	if !readEvalJSON(w, r, &body, 4<<20, false) {
		return k.EvalSuiteInput{}, false
	}
	out := k.EvalSuiteInput{Name: body.Name, Description: body.Description}
	if body.Cases != nil {
		out.Cases = make([]k.EvalCase, len(body.Cases))
	}
	for i, input := range body.Cases {
		c := input.EvalCase
		if c.ID != "" {
			if _, e := uuid.Parse(c.ID); e != nil && c.CaseKey == "" {
				c.CaseKey, c.ID = c.ID, ""
			}
		}
		if c.ExpectedTitle == "" {
			c.ExpectedTitle = input.Title
		}
		if c.ExpectedEvidence == nil {
			c.ExpectedEvidence = input.Evidence
		}
		if c.ExpectedLine == 0 {
			c.ExpectedLine = input.Line
		}
		c.RequireFirst = c.RequireFirst || input.First
		c.SortOrder = int32(i + 1)
		if input.Order != nil {
			c.SortOrder = *input.Order
		}
		out.Cases[i] = c
	}
	return out, true
}
func readEvalJSON(w http.ResponseWriter, r *http.Request, v any, limit int64, optional bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		if optional && errors.Is(err, io.EOF) {
			return true
		}
		knowledgeError(w, r, k.ErrInvalid)
		return false
	}
	if d.Decode(&struct{}{}) != io.EOF {
		knowledgeError(w, r, k.ErrInvalid)
		return false
	}
	return true
}
func (h *KnowledgeHandler) EvalCapabilities(c *gin.Context) {
	if _, ok := knowledgeUser(c.Writer, c.Request); !ok {
		return
	}
	WriteJSON(c.Writer, http.StatusOK, map[string]bool{"judge": h.service.Judge != nil})
}

func (h *KnowledgeHandler) EvalSuites(c *gin.Context) {
	w, r := c.Writer, c.Request
	p, ok := knowledgeUser(w, r)
	if !ok {
		return
	}
	id := c.Param("id")
	ctx := r.Context()
	if r.Method == http.MethodGet {
		v, e := h.service.Repo.EvalSuites(ctx, p, id)
		knowledgeResult(w, r, v, e)
		return
	}
	in, ok := readEvalSuite(w, r)
	if !ok {
		return
	}
	v, e := h.service.Repo.SaveEvalSuite(ctx, p, id, "", in)
	knowledgeResult(w, r, v, e)
}
func (h *KnowledgeHandler) EvalSuite(c *gin.Context) {
	w, r := c.Writer, c.Request
	p, ok := knowledgeUser(w, r)
	if !ok {
		return
	}
	id := c.Param("suiteID")
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		v, e := h.service.Repo.EvalSuite(ctx, p, id)
		knowledgeResult(w, r, v, e)
	case http.MethodDelete:
		knowledgeResult(w, r, map[string]bool{"deleted": true}, h.service.Repo.DeleteEvalSuite(ctx, p, id))
	case http.MethodPut:
		in, ok := readEvalSuite(w, r)
		if !ok {
			return
		}
		v, e := h.service.Repo.SaveEvalSuite(ctx, p, "", id, in)
		knowledgeResult(w, r, v, e)
	}
}
func (h *KnowledgeHandler) EvalRuns(c *gin.Context) {
	w, r := c.Writer, c.Request
	p, ok := knowledgeUser(w, r)
	if !ok {
		return
	}
	id := c.Param("suiteID")
	ctx := r.Context()
	if r.Method == http.MethodGet {
		v, e := h.service.Repo.EvalRuns(ctx, p, id)
		knowledgeResult(w, r, v, e)
		return
	}
	in := struct {
		TopK  int  `json:"top_k"`
		Judge bool `json:"judge"`
	}{TopK: 5}
	if !readEvalJSON(w, r, &in, 4096, true) {
		return
	}
	v, e := h.service.QueueEval(ctx, p, id, in.TopK, in.Judge)
	if e != nil {
		knowledgeError(w, r, e)
		return
	}
	WriteJSON(w, http.StatusAccepted, v)
}
func (h *KnowledgeHandler) EvalRun(c *gin.Context) {
	w, r := c.Writer, c.Request
	p, ok := knowledgeUser(w, r)
	if !ok {
		return
	}
	v, e := h.service.Repo.EvalRun(r.Context(), p, c.Param("runID"))
	knowledgeResult(w, r, v, e)
}
func (h *KnowledgeHandler) EvalTrace(c *gin.Context) {
	w, r := c.Writer, c.Request
	p, ok := knowledgeUser(w, r)
	if !ok {
		return
	}
	var in struct {
		Query            string   `json:"query"`
		Judge            bool     `json:"judge"`
		TopK             int      `json:"top_k"`
		ExpectedTitle    string   `json:"expected_title"`
		ExpectedEvidence []string `json:"expected_evidence"`
		ExpectedLine     int32    `json:"expected_line"`
		ExpectedHeading  string   `json:"expected_heading"`
		RequireFirst     bool     `json:"require_first"`
		NoAnswer         bool     `json:"no_answer"`
	}
	if !knowledgeJSON(w, r, &in) {
		return
	}
	testCase := k.EvalCase{Query: in.Query, ExpectedTitle: in.ExpectedTitle, ExpectedEvidence: in.ExpectedEvidence, ExpectedLine: in.ExpectedLine,
		ExpectedHeading: in.ExpectedHeading, RequireFirst: in.RequireFirst, NoAnswer: in.NoAnswer}
	v, e := h.service.Trace(r.Context(), p, c.Param("id"), testCase, in.TopK, in.Judge)
	knowledgeResult(w, r, v, e)
}
