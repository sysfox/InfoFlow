package gitlink

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

const (
	maxExtractedIssues = 50
	maxWebhookLinks    = 100
)

var issueIdentRe = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}_.-]{0,63}-\d+`)

type extractedLink struct {
	Kind       string
	RefID      string
	Title      string
	URL        string
	Status     string
	AuthorName string
	Metadata   map[string]any
	Issues     []string
	Merged     bool
}

func isIdentBoundary(s string, idx int, before bool) bool {
	if before {
		if idx <= 0 {
			return true
		}
		rs := []rune(s[:idx])
		r := rs[len(rs)-1]
		return !(r == '_' || r == '.' || r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
	}
	if idx >= len(s) {
		return true
	}
	r := rune(s[idx])
	return !(r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
}

func addExtractedIdent(seen map[string]struct{}, out []string, ident string) []string {
	if ident == "" || len(out) >= maxExtractedIssues {
		return out
	}
	if _, ok := seen[ident]; ok {
		return out
	}
	seen[ident] = struct{}{}
	return append(out, ident)
}

func extractIdentifiers(texts ...string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, t := range texts {
		if t == "" {
			continue
		}
		matches := issueIdentRe.FindAllStringIndex(t, -1)
		for _, idx := range matches {
			if !isIdentBoundary(t, idx[0], true) || !isIdentBoundary(t, idx[1], false) {
				continue
			}
			m := t[idx[0]:idx[1]]
			out = addExtractedIdent(seen, out, m)
			if len(out) >= maxExtractedIssues {
				return out
			}
			// For hyphenated tokens like "feature-FE-CORE-42", also emit hyphen-boundary suffixes
			// ("FE-CORE-42", "CORE-42") while preserving the full identifier first.
			numSep := strings.LastIndexByte(m, '-')
			for i := 0; i < numSep; i++ {
				if m[i] == '-' && i+1 < numSep {
					out = addExtractedIdent(seen, out, m[i+1:])
					if len(out) >= maxExtractedIssues {
						return out
					}
				}
			}
		}
	}
	return out
}

func verifyHMACSHA256(secret string, body []byte, providedHex string) bool {
	providedHex = strings.TrimSpace(providedHex)
	providedHex = strings.TrimPrefix(strings.ToLower(providedHex), "sha256=")
	provided, err := hex.DecodeString(providedHex)
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := mac.Sum(nil)
	return subtle.ConstantTimeCompare(expected, provided) == 1
}

func verifyConstantString(expected, provided string) bool {
	if expected == "" || provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

func verifyWebhookRequest(provider, secret string, r *http.Request, body []byte) bool {
	if secret == "" {
		return false
	}
	switch provider {
	case "github":
		sig := r.Header.Get("X-Hub-Signature-256")
		return verifyHMACSHA256(secret, body, sig)
	case "gitea":
		if sig := r.Header.Get("X-Gitea-Signature"); sig != "" {
			return verifyHMACSHA256(secret, body, sig)
		}
		return verifyHMACSHA256(secret, body, r.Header.Get("X-Hub-Signature-256"))
	case "gitlab":
		return verifyConstantString(secret, r.Header.Get("X-Gitlab-Token"))
	case "generic":
		if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" {
			return verifyHMACSHA256(secret, body, sig)
		}
		return verifyConstantString(secret, r.Header.Get("X-Webhook-Token"))
	default:
		return false
	}
}

func trimTitle(s string, max int) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

func parseWebhookLinks(provider string, r *http.Request, body []byte) []extractedLink {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	out := make([]extractedLink, 0)

	// GitHub / Gitea pull_request or GitLab merge_request
	if pr, ok := payload["pull_request"].(map[string]any); ok {
		number := ""
		if pr["number"] != nil {
			number = fmt.Sprint(pr["number"])
		}
		title := asString(pr["title"])
		prBody := asString(pr["body"])
		state := strings.ToLower(asString(pr["state"]))
		merged, _ := pr["merged"].(bool)
		if merged {
			state = "merged"
		}
		branch := ""
		if head, ok := pr["head"].(map[string]any); ok {
			branch = asString(head["ref"])
		}
		author := ""
		if u, ok := pr["user"].(map[string]any); ok {
			author = asString(u["login"])
		}
		prURL := sanitizeExternalURL(asString(pr["html_url"]))
		idents := extractIdentifiers(title, prBody, branch)
		if len(idents) > 0 && number != "" {
			out = append(out, extractedLink{
				Kind:       "pr",
				RefID:      "pr:" + number,
				Title:      trimTitle(title, 200),
				URL:        prURL,
				Status:     state,
				AuthorName: trimTitle(author, 120),
				Metadata: map[string]any{
					"provider": provider,
					"branch":   branch,
					"action":   asString(payload["action"]),
				},
				Issues: idents,
				Merged: merged,
			})
		}
	}

	if oa, ok := payload["object_attributes"].(map[string]any); ok && asString(payload["object_kind"]) == "merge_request" {
		iid := ""
		if oa["iid"] != nil {
			iid = fmt.Sprint(oa["iid"])
		}
		title := asString(oa["title"])
		desc := asString(oa["description"])
		state := strings.ToLower(asString(oa["state"]))
		branch := asString(oa["source_branch"])
		merged := state == "merged"
		author := ""
		if u, ok := payload["user"].(map[string]any); ok {
			author = asString(u["name"])
		}
		mrURL := sanitizeExternalURL(asString(oa["url"]))
		idents := extractIdentifiers(title, desc, branch)
		if len(idents) > 0 && iid != "" {
			out = append(out, extractedLink{
				Kind:       "mr",
				RefID:      "mr:" + iid,
				Title:      trimTitle(title, 200),
				URL:        mrURL,
				Status:     state,
				AuthorName: trimTitle(author, 120),
				Metadata: map[string]any{
					"provider": provider,
					"branch":   branch,
					"action":   asString(oa["action"]),
				},
				Issues: idents,
				Merged: merged,
			})
		}
	}

	// Branch reference (push / create events)
	if ref := asString(payload["ref"]); strings.HasPrefix(ref, "refs/heads/") {
		branch := strings.TrimPrefix(ref, "refs/heads/")
		idents := extractIdentifiers(branch)
		if len(idents) > 0 {
			out = append(out, extractedLink{
				Kind:   "branch",
				RefID:  branch,
				Title:  trimTitle(branch, 200),
				Status: "active",
				Metadata: map[string]any{
					"provider": provider,
					"event":    r.Header.Get("X-GitHub-Event"),
				},
				Issues: idents,
			})
		}
	}

	// Commits (GitHub/GitLab/Gitea push events)
	if commits, ok := payload["commits"].([]any); ok {
		for _, cRaw := range commits {
			if len(out) >= maxWebhookLinks {
				break
			}
			c, ok := cRaw.(map[string]any)
			if !ok {
				continue
			}
			sha := asString(c["id"])
			if sha == "" {
				sha = asString(c["sha"])
			}
			msg := asString(c["message"])
			if sha == "" || msg == "" {
				continue
			}
			author := ""
			if a, ok := c["author"].(map[string]any); ok {
				author = asString(a["name"])
				if author == "" {
					author = asString(a["username"])
				}
			}
			cURL := sanitizeExternalURL(asString(c["url"]))
			idents := extractIdentifiers(msg)
			if len(idents) == 0 {
				continue
			}
			shortSHA := sha
			if len(shortSHA) > 12 {
				shortSHA = shortSHA[:12]
			}
			out = append(out, extractedLink{
				Kind:       "commit",
				RefID:      shortSHA,
				Title:      trimTitle(msg, 200),
				URL:        cURL,
				Status:     "committed",
				AuthorName: trimTitle(author, 120),
				Metadata: map[string]any{
					"provider": provider,
					"sha":      sha,
				},
				Issues: idents,
			})
		}
	}

	// Generic flat payload fallback: {kind, ref_id, title, url, status, author, text}
	if len(out) == 0 && provider == "generic" {
		kind := strings.ToLower(asString(payload["kind"]))
		if kind == "commit" || kind == "branch" || kind == "pr" || kind == "mr" {
			refID := asString(payload["ref_id"])
			title := asString(payload["title"])
			text := asString(payload["text"])
			status := strings.ToLower(asString(payload["status"]))
			idents := extractIdentifiers(refID, title, text)
			if len(idents) > 0 && refID != "" {
				out = append(out, extractedLink{
					Kind:       kind,
					RefID:      trimTitle(refID, 120),
					Title:      trimTitle(title, 200),
					URL:        sanitizeExternalURL(asString(payload["url"])),
					Status:     trimTitle(status, 40),
					AuthorName: trimTitle(asString(payload["author_name"]), 120),
					Metadata:   map[string]any{"provider": "generic"},
					Issues:     idents,
					Merged:     (kind == "pr" || kind == "mr") && status == "merged",
				})
			}
		}
	}

	return out
}

func asString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}
