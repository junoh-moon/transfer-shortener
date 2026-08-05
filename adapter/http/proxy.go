package http

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type TransferProxy struct {
	backendURL string
	publicURL  string
	client     *http.Client
}

func NewTransferProxy(backendURL, publicURL string) *TransferProxy {
	return &TransferProxy{
		backendURL: backendURL,
		publicURL:  publicURL,
		client: &http.Client{
			Timeout: 10 * time.Minute,
		},
	}
}

func (p *TransferProxy) ProxyUpload(w http.ResponseWriter, r *http.Request) (string, error) {
	targetURL := p.backendURL + r.URL.Path

	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		return "", err
	}

	req.ContentLength = r.ContentLength
	for key, values := range r.Header {
		if key == "Host" {
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("backend returned %d: %s", resp.StatusCode, string(body))
	}

	// Transform internal backend URL to public URL
	publicParsed, _ := url.Parse(p.publicURL)

	// Forward the deletion URL rewritten to the public host; the web
	// frontend dereferences this header unconditionally after upload.
	if deleteURL := resp.Header.Get("X-Url-Delete"); deleteURL != "" {
		if parsed, err := url.Parse(deleteURL); err == nil {
			parsed.Scheme = publicParsed.Scheme
			parsed.Host = publicParsed.Host
			w.Header().Set("X-Url-Delete", parsed.String())
		}
	}

	returnedURL, err := url.Parse(strings.TrimSpace(string(body)))
	if err != nil {
		return "", err
	}
	returnedURL.Scheme = publicParsed.Scheme
	returnedURL.Host = publicParsed.Host
	return returnedURL.String(), nil
}

func (p *TransferProxy) ProxyInline(w http.ResponseWriter, r *http.Request, fullURL string) {
	parsed, err := url.Parse(fullURL)
	if err != nil {
		http.Error(w, "Invalid stored URL", http.StatusInternalServerError)
		return
	}

	// Stored full URL path looks like /<backend-token>/<filename>.
	// Fetch via /get/... so transfer.sh preserves the original Content-Type
	// (its /inline/ path downgrades HTML to text/plain for XSS protection).
	// Use EscapedPath so filenames with spaces or reserved chars stay valid.
	escParts := strings.SplitN(strings.TrimPrefix(parsed.EscapedPath(), "/"), "/", 2)
	if len(escParts) != 2 || escParts[0] == "" || escParts[1] == "" {
		http.Error(w, "Invalid stored URL format", http.StatusInternalServerError)
		return
	}
	escToken, escFilename := escParts[0], escParts[1]
	filename, err := url.PathUnescape(escFilename)
	if err != nil {
		http.Error(w, "Invalid stored URL format", http.StatusInternalServerError)
		return
	}
	targetURL := p.backendURL + "/get/" + escToken + "/" + escFilename

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}

	for key, values := range r.Header {
		if key == "Host" {
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		http.Error(w, "Backend error", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for key, values := range resp.Header {
		if strings.EqualFold(key, "Content-Disposition") {
			continue
		}
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": filename}))

	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func (p *TransferProxy) ProxyGet(w http.ResponseWriter, r *http.Request) {
	targetURL := p.backendURL + r.URL.Path

	req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}

	// Set Host header to public URL so backend generates correct URLs
	publicParsed, _ := url.Parse(p.publicURL)
	req.Host = publicParsed.Host

	for key, values := range r.Header {
		if key == "Host" {
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		http.Error(w, "Backend error", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// Copy response headers
	for key, values := range resp.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}

	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
