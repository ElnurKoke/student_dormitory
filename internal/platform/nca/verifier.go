package nca

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"student_dormitory/internal/platform/requestid"
)

// ValidateEndpoint prevents sending certificate data over plaintext remote HTTP.
// The endpoint is operator configuration and is never taken from a browser.
func ValidateEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ErrUnavailable
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		ip := net.ParseIP(u.Hostname())
		if u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return ErrUnavailable
}

type Verifier struct {
	endpoint string
	client   *http.Client
	now      func() time.Time
	log      *slog.Logger
}

// NewVerifier logs only fixed rejection codes, never the CMS, certificate
// fields or NCANode messages. A nil logger disables these diagnostics.
func NewVerifier(endpoint string, log *slog.Logger) (*Verifier, error) {
	if err := ValidateEndpoint(endpoint); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Verifier{endpoint: strings.TrimRight(endpoint, "/"), now: time.Now, log: log, client: &http.Client{
		Transport: transport, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

type certificate struct {
	Valid       bool                                                       `json:"valid"`
	NotBefore   time.Time                                                  `json:"notBefore"`
	NotAfter    time.Time                                                  `json:"notAfter"`
	KeyUsage    string                                                     `json:"keyUsage"`
	Subject     struct{ IIN, CommonName, LastName, Email, Country string } `json:"subject"`
	Revocations []struct {
		By      string `json:"by"`
		Revoked *bool  `json:"revoked"`
	} `json:"revocations"`
}

type verification struct {
	Status  int  `json:"status"`
	Valid   bool `json:"valid"`
	Signers []struct {
		Status        string        `json:"status"`
		SubIndication string        `json:"subIndication"`
		Certificates  []certificate `json:"certificates"`
	} `json:"signers"`
}

// enumValue keeps NCANode enum-like values loggable without risking free text.
var enumValue = regexp.MustCompile(`^[A-Z_]{1,32}$`)

func safeEnum(value string) string {
	if enumValue.MatchString(value) {
		return value
	}
	return "other"
}

// reject records why a signature was refused. Codes and enum values only.
func (v *Verifier) reject(ctx context.Context, err error, reason string, attrs ...any) error {
	level := slog.LevelWarn
	if errors.Is(err, ErrUnavailable) {
		level = slog.LevelError
	}
	attrs = append([]any{"request_id", requestid.FromContext(ctx), "reason", reason}, attrs...)
	v.log.Log(ctx, level, "nca verification rejected", attrs...)
	return err
}

func (v *Verifier) Verify(ctx context.Context, signature string, expected []byte) (Identity, error) {
	normalized, err := normalizeSignature(signature)
	if err != nil || len(expected) == 0 {
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "cms_format")
	}
	signature = normalized
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var report verification
	if err := v.post(ctx, "/cms/verify", struct {
		CMS             string   `json:"cms"`
		RevocationCheck []string `json:"revocationCheck"`
	}{signature, []string{"OCSP", "CRL"}}, &report); err != nil {
		return Identity{}, err
	}
	if report.Status != 200 || !report.Valid || len(report.Signers) != 1 {
		attrs := []any{"report_status", report.Status, "report_valid", report.Valid, "signers", len(report.Signers)}
		if len(report.Signers) > 0 {
			signer := report.Signers[0]
			attrs = append(attrs, "signer_status", safeEnum(signer.Status), "sub_indication", safeEnum(signer.SubIndication), "certificates", len(signer.Certificates))
			if len(signer.Certificates) > 0 {
				attrs = append(attrs, revocationAttrs(signer.Certificates[0])...)
			}
		}
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "report_invalid", attrs...)
	}
	signer := report.Signers[0]
	if signer.Status != "VALID" || len(signer.Certificates) != 1 {
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "signer_invalid", "signer_status", safeEnum(signer.Status), "sub_indication", safeEnum(signer.SubIndication), "certificates", len(signer.Certificates))
	}
	cert := signer.Certificates[0]
	now := v.now()
	switch {
	case !cert.Valid:
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "certificate_not_valid", revocationAttrs(cert)...)
	case cert.NotBefore.IsZero() || cert.NotAfter.IsZero():
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "certificate_dates_missing")
	case now.Before(cert.NotBefore) || !now.Before(cert.NotAfter):
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "certificate_expired_or_not_yet_valid")
	case cert.Subject.Country != "KZ":
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "certificate_country")
	case cert.KeyUsage != "AUTH" && cert.KeyUsage != "SIGN":
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "certificate_key_usage", "key_usage", safeEnum(cert.KeyUsage))
	}
	ocsp := false
	for _, revocation := range cert.Revocations {
		if revocation.Revoked == nil {
			return Identity{}, v.reject(ctx, ErrInvalidSignature, "revocation_unknown", revocationAttrs(cert)...)
		}
		if *revocation.Revoked {
			return Identity{}, v.reject(ctx, ErrInvalidSignature, "certificate_revoked", revocationAttrs(cert)...)
		}
		if revocation.By == "OCSP" {
			ocsp = true
		}
	}
	if !ocsp {
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "ocsp_missing", revocationAttrs(cert)...)
	}
	name := strings.TrimSpace(cert.Subject.CommonName)
	// NCANode maps the certificate's G attribute to subject.lastName. NCA
	// certificates can keep the patronymic there rather than in CN.
	if part := strings.TrimSpace(cert.Subject.LastName); name != "" && part != "" && !strings.Contains(" "+strings.ToUpper(name)+" ", " "+strings.ToUpper(part)+" ") {
		name += " " + part
	}
	identity := Identity{IIN: cert.Subject.IIN, Name: name, Email: strings.TrimSpace(cert.Subject.Email)}
	if err := identity.Validate(); err != nil {
		return Identity{}, v.reject(ctx, err, "identity_fields")
	}
	// Verification alone does not bind an attached CMS to the supplied challenge.
	// Extract the content from the exact verified CMS and compare the bytes.
	var content struct {
		Status int    `json:"status"`
		Data   string `json:"data"`
	}
	if err := v.post(ctx, "/cms/extract", struct {
		CMS string `json:"cms"`
	}{signature}, &content); err != nil {
		return Identity{}, err
	}
	actual, err := base64.StdEncoding.Strict().DecodeString(content.Data)
	if err != nil || content.Status != 200 || subtle.ConstantTimeCompare(actual, expected) != 1 {
		return Identity{}, v.reject(ctx, ErrInvalidSignature, "content_mismatch", "extract_status", content.Status)
	}
	return identity, nil
}

// revocationAttrs summarises revocation entries by source and outcome only.
func revocationAttrs(cert certificate) []any {
	parts := make([]string, 0, len(cert.Revocations))
	for _, revocation := range cert.Revocations {
		result := "unknown"
		if revocation.Revoked != nil {
			result = "good"
			if *revocation.Revoked {
				result = "revoked"
			}
		}
		parts = append(parts, safeEnum(revocation.By)+":"+result)
	}
	return []any{"revocations", strings.Join(parts, ",")}
}

func (v *Verifier) post(ctx context.Context, path string, body, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return ErrUnavailable
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, v.endpoint+path, bytes.NewReader(data))
	if err != nil {
		return ErrUnavailable
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := v.client.Do(request)
	if err != nil {
		reason := "ncanode_unreachable"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "ncanode_timeout"
		}
		return v.reject(ctx, ErrUnavailable, reason, "path", path)
	}
	defer response.Body.Close()
	if response.StatusCode == 400 || response.StatusCode == 422 {
		return v.reject(ctx, ErrInvalidSignature, "ncanode_refused", "path", path, "http_status", response.StatusCode)
	}
	if response.StatusCode != http.StatusOK {
		return v.reject(ctx, ErrUnavailable, "ncanode_http_status", "path", path, "http_status", response.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return v.reject(ctx, ErrUnavailable, "ncanode_response_read", "path", path)
	}
	if err := json.Unmarshal(data, result); err != nil {
		return v.reject(ctx, ErrUnavailable, "ncanode_response_json", "path", path)
	}
	return nil
}
