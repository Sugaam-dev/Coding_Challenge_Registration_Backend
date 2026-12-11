package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

type azureMailer struct {
	tenantID     string
	clientID     string
	clientSecret string
	sender       string
	httpClient   *http.Client

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
}

func newAzureMailer(tenantID, clientID, clientSecret, sender string) *azureMailer {
	return &azureMailer{
		tenantID:     tenantID,
		clientID:     clientID,
		clientSecret: clientSecret,
		sender:       sender,
		httpClient:   &http.Client{Timeout: 12 * time.Second},
	}
}

func (a *azureMailer) invalidateToken() {
	a.mu.Lock()
	a.accessToken = ""
	a.expiresAt = time.Time{}
	a.mu.Unlock()
}

func (a *azureMailer) getAccessToken(ctx context.Context) (string, error) {
	a.mu.Lock()
	if a.accessToken != "" && time.Now().UTC().Before(a.expiresAt) {
		tok := a.accessToken
		a.mu.Unlock()
		return tok, nil
	}
	a.mu.Unlock()

	endpoint := fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", url.PathEscape(a.tenantID))
	form := url.Values{}
	form.Set("client_id", a.clientID)
	form.Set("client_secret", a.clientSecret)
	form.Set("scope", "https://graph.microsoft.com/.default")
	form.Set("grant_type", "client_credentials")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("azure token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("azure token post: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("azure token status %d: %s", resp.StatusCode, string(body))
	}

	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.AccessToken == "" {
		return "", fmt.Errorf("azure token parse failed")
	}

	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if ttl > 90*time.Second {
		ttl -= 60 * time.Second
	} else {
		ttl = 30 * time.Second
	}

	a.mu.Lock()
	a.accessToken = parsed.AccessToken
	a.expiresAt = time.Now().UTC().Add(ttl)
	a.mu.Unlock()
	return parsed.AccessToken, nil
}

func (a *azureMailer) sendMail(ctx context.Context, to, subject, textBody, htmlBody string) error {
	tok, err := a.getAccessToken(ctx)
	if err != nil {
		return err
	}

	contentType := "HTML"
	content := htmlBody
	if content == "" {
		contentType = "Text"
		content = textBody
	}

	payload := map[string]interface{}{
		"message": map[string]interface{}{
			"subject": subject,
			"body": map[string]string{
				"contentType": contentType,
				"content":     content,
			},
			"toRecipients": []map[string]interface{}{
				{
					"emailAddress": map[string]string{
						"address": to,
					},
				},
			},
		},
		"saveToSentItems": false,
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	endpoint := fmt.Sprintf("https://graph.microsoft.com/v1.0/users/%s/sendMail", url.PathEscape(a.sender))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("azure sendMail request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("azure sendMail post: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		a.invalidateToken()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		return fmt.Errorf("azure graph status %d: %s", resp.StatusCode, string(errBody))
	}
	return nil
}
