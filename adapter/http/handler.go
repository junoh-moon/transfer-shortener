package http

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"transfer-shortener/domain/entity"
)

type CreateShortURLUseCase interface {
	Execute(ctx context.Context, fullURL string) (*entity.ShortURL, error)
}

type ResolveShortURLUseCase interface {
	Execute(ctx context.Context, token string) (string, error)
}

type BackendProxy interface {
	ProxyUpload(w http.ResponseWriter, r *http.Request) (string, error)
	ProxyGet(w http.ResponseWriter, r *http.Request)
	ProxyInline(w http.ResponseWriter, r *http.Request, fullURL string)
}

type Handler struct {
	createUC  CreateShortURLUseCase
	resolveUC ResolveShortURLUseCase
	proxy     BackendProxy
	publicURL string
}

func NewHandler(
	createUC CreateShortURLUseCase,
	resolveUC ResolveShortURLUseCase,
	proxy BackendProxy,
	publicURL string,
) *Handler {
	return &Handler{
		createUC:  createUC,
		resolveUC: resolveUC,
		proxy:     proxy,
		publicURL: publicURL,
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/health":
		h.handleHealth(w, r)
	case r.Method == http.MethodPut || r.Method == http.MethodPost:
		h.handleUpload(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/":
		h.handleIndex(w, r)
	case r.Method == http.MethodGet:
		h.handleGet(w, r)
	case r.Method == http.MethodDelete:
		// Deletion URLs (X-Url-Delete) point at backend paths; pass through.
		h.proxy.ProxyGet(w, r)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleUpload(w http.ResponseWriter, r *http.Request) {
	fullURL, err := h.proxy.ProxyUpload(w, r)
	if err != nil {
		log.Printf("proxy error: %v", err)
		http.Error(w, "Backend error", http.StatusBadGateway)
		return
	}

	shortURL, err := h.createUC.Execute(r.Context(), fullURL)
	if err != nil {
		log.Printf("create short URL error: %v", err)
		http.Error(w, "Failed to create short URL", http.StatusInternalServerError)
		return
	}

	result := fmt.Sprintf("%s/%s\n", h.publicURL, shortURL.Token)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(result))
}

func (h *Handler) handleGet(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")

	// Inline serving: /<short-token>/inline serves the file with
	// Content-Disposition: inline so browsers render HTML instead of downloading.
	if token, ok := strings.CutSuffix(path, "/inline"); ok && !strings.Contains(token, "/") {
		if fullURL, err := h.resolveUC.Execute(r.Context(), token); err == nil {
			h.proxy.ProxyInline(w, r, fullURL)
			return
		}
		// First segment is not a short token; fall through to normal proxy
		// (covers the unlikely case of a backend file literally named "inline").
	}

	// If path contains slash (e.g., "abc12/file.txt"), proxy to backend
	if strings.Contains(path, "/") {
		h.proxy.ProxyGet(w, r)
		return
	}

	// Try to resolve as short token
	fullURL, err := h.resolveUC.Execute(r.Context(), path)
	if err != nil {
		// Not a short token, proxy to backend
		h.proxy.ProxyGet(w, r)
		return
	}

	http.Redirect(w, r, fullURL, http.StatusTemporaryRedirect)
}

func (h *Handler) handleIndex(w http.ResponseWriter, r *http.Request) {
	// Vary header for CDN caching - response differs based on Accept header
	w.Header().Add("Vary", "Accept")

	// Browser requests (Accept: text/html) get proxied to backend for web frontend
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "text/html") {
		h.proxy.ProxyGet(w, r)
		return
	}

	// CLI requests get usage text
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "Transfer Shortener\n\n")
	fmt.Fprintf(w, "Upload: curl --upload-file ./file.txt %s/file.txt\n", h.publicURL)
	fmt.Fprintf(w, "Or:     curl -F filedata=@./file.txt %s/\n", h.publicURL)
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}
