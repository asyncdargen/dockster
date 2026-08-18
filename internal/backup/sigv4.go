package backup

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Подпись AWS Signature Version 4. Своя реализация вместо aws-sdk-go: нужны ровно
// четыре запроса (PUT, GET, DELETE, ListObjectsV2), а SDK тянет за собой десятки
// пакетов. Схема описана в документации AWS «Signature Version 4 signing process».

const (
	algorithm    = "AWS4-HMAC-SHA256"
	terminator   = "aws4_request"
	timeFormat   = "20060102T150405Z"
	dateFormat   = "20060102"
	unsignedBody = "UNSIGNED-PAYLOAD"
)

// SignV4 подписывает запрос, проставляя заголовки x-amz-date, x-amz-content-sha256
// и Authorization. payloadHash — SHA256 тела в hex либо UNSIGNED-PAYLOAD.
func SignV4(req *http.Request, accessKey, secretKey, region, service, payloadHash string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format(timeFormat)
	scopeDate := now.Format(dateFormat)

	if req.Host != "" {
		req.Header.Set("Host", req.Host)
	} else {
		req.Header.Set("Host", req.URL.Host)
	}
	req.Header.Set("X-Amz-Date", amzDate)
	if service == "s3" {
		req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	}

	signed, canonicalHeaders := canonicalizeHeaders(req)
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI(req),
		canonicalQuery(req),
		canonicalHeaders,
		signed,
		payloadHash,
	}, "\n")

	scope := strings.Join([]string{scopeDate, region, service, terminator}, "/")
	stringToSign := strings.Join([]string{
		algorithm,
		amzDate,
		scope,
		hashHex([]byte(canonicalRequest)),
	}, "\n")

	key := signingKey(secretKey, scopeDate, region, service)
	signature := hex.EncodeToString(hmacSHA256(key, stringToSign))

	req.Header.Set("Authorization", algorithm+
		" Credential="+accessKey+"/"+scope+
		", SignedHeaders="+signed+
		", Signature="+signature)
}

// canonicalizeHeaders собирает список подписываемых заголовков и их каноничный вид.
func canonicalizeHeaders(req *http.Request) (signed, canonical string) {
	names := make([]string, 0, len(req.Header)+1)
	values := map[string]string{}
	for name, vals := range req.Header {
		lower := strings.ToLower(name)
		// Authorization появится позже, а user-agent серверы дописывают сами.
		if lower == "authorization" || lower == "user-agent" {
			continue
		}
		trimmed := make([]string, 0, len(vals))
		for _, v := range vals {
			trimmed = append(trimmed, strings.Join(strings.Fields(v), " "))
		}
		names = append(names, lower)
		values[lower] = strings.Join(trimmed, ",")
	}
	sort.Strings(names)

	var sb strings.Builder
	for _, n := range names {
		sb.WriteString(n)
		sb.WriteString(":")
		sb.WriteString(values[n])
		sb.WriteString("\n")
	}
	return strings.Join(names, ";"), sb.String()
}

// canonicalURI повторяет правило S3: путь кодируется, но слэши остаются слэшами.
func canonicalURI(req *http.Request) string {
	path := req.URL.EscapedPath()
	if path == "" {
		return "/"
	}
	return path
}

func canonicalQuery(req *http.Request) string {
	q := req.URL.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, uriEscape(k)+"="+uriEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// uriEscape кодирует по правилам AWS: незарезервированными считаются только
// A–Z a–z 0–9 - _ . ~, всё остальное — %XX в верхнем регистре.
func uriEscape(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			sb.WriteByte(c)
		default:
			sb.WriteString("%")
			sb.WriteString(strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return sb.String()
}

// escapeKeyPath кодирует ключ объекта для пути запроса, сохраняя разделители.
func escapeKeyPath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = uriEscape(p)
	}
	return strings.Join(parts, "/")
}

func signingKey(secret, date, region, service string) []byte {
	k := hmacSHA256([]byte("AWS4"+secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	return hmacSHA256(k, terminator)
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
