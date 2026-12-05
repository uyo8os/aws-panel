package http

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/uyo8os/aws-panel/internal/app/buildinfo"
	"github.com/uyo8os/aws-panel/internal/transport/http/view"
	"github.com/uyo8os/aws-panel/web"
)

const (
	latestReleaseURL = "https://api.github.com/repos/uyo8os/aws-panel/releases/latest"
	releaseTagURL    = "https://github.com/uyo8os/aws-panel/releases/tag/"
)

var stableTag = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)

type AboutHandler struct {
	renderer *web.Renderer
	client   *http.Client
}

type updateResult struct {
	Message string
	URL     string
}

type aboutPage struct {
	Version string
	CSRF    string
	Update  updateResult
}

func NewAbout(renderer *web.Renderer) *AboutHandler {
	return &AboutHandler{renderer: renderer, client: &http.Client{Timeout: 5 * time.Second}}
}

func (h *AboutHandler) Page(ctx context.Context, c *app.RequestContext) {
	h.renderPage(ctx, c, updateResult{}, http.StatusOK)
}

func (h *AboutHandler) CheckUpdate(ctx context.Context, c *app.RequestContext) {
	result, status := h.checkRelease(ctx, "v"+buildinfo.Version)
	if strings.EqualFold(string(c.GetHeader("HX-Request")), "true") {
		body, err := h.renderer.Render("about-update-result", result)
		view.HTML(c, status, body, err)
		return
	}
	h.renderPage(ctx, c, result, status)
}

func (h *AboutHandler) renderPage(ctx context.Context, c *app.RequestContext, result updateResult, status int) {
	layout := view.Layout(ctx, "关于", "about")
	model := aboutPage{Version: "v" + buildinfo.Version, CSRF: layout.CSRF, Update: result}
	body, err := h.renderer.Page("about", layout, model)
	view.HTML(c, status, body, err)
}

func (h *AboutHandler) checkRelease(ctx context.Context, current string) (updateResult, int) {
	unavailable := updateResult{Message: "暂时无法检查更新，请稍后重试。"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		return unavailable, http.StatusServiceUnavailable
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AWS-Panel")
	resp, err := h.client.Do(req)
	if err != nil {
		return unavailable, http.StatusServiceUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return updateResult{Message: "暂无正式发布版本。"}, http.StatusOK
	}
	if resp.StatusCode != http.StatusOK {
		return unavailable, http.StatusServiceUnavailable
	}
	var release struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
		return unavailable, http.StatusServiceUnavailable
	}
	order, valid := compareVersionTags(release.Tag, current)
	if !valid {
		return unavailable, http.StatusServiceUnavailable
	}
	switch {
	case order > 0:
		return updateResult{Message: "发现新版本 " + release.Tag, URL: releaseTagURL + release.Tag}, http.StatusOK
	case order < 0:
		return updateResult{Message: "当前版本高于最新正式版 " + release.Tag}, http.StatusOK
	default:
		return updateResult{Message: "当前已是最新版本。"}, http.StatusOK
	}
}

func compareVersionTags(a, b string) (int, bool) {
	left, right := stableTag.FindStringSubmatch(a), stableTag.FindStringSubmatch(b)
	if left == nil || right == nil {
		return 0, false
	}
	for i := 1; i < len(left); i++ {
		// Equal-length decimal strings compare numerically without integer conversion.
		x, y := strings.TrimLeft(left[i], "0"), strings.TrimLeft(right[i], "0")
		if len(x) != len(y) {
			return len(x) - len(y), true
		}
		if order := strings.Compare(x, y); order != 0 {
			return order, true
		}
	}
	return 0, true
}
