package backup

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Контрольный пример из документации AWS (набор тестов подписи, случай get-vanilla):
// ключ AKIDEXAMPLE, регион us-east-1, служба service, 30 августа 2015 года.
func TestSignV4KnownVector(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://example.amazonaws.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	SignV4(req, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
		"us-east-1", "service", hashHex(nil), when)

	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, " +
		"SignedHeaders=host;x-amz-date, " +
		"Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("подпись разошлась с эталоном\nполучено: %s\nожидалось: %s", got, want)
	}
	if got := req.Header.Get("X-Amz-Date"); got != "20150830T123600Z" {
		t.Errorf("x-amz-date = %s", got)
	}
}

// У службы s3 в подпись обязан входить хеш тела: без него хранилище отвечает 403.
func TestSignV4S3AddsContentHash(t *testing.T) {
	req, err := http.NewRequest(http.MethodPut, "https://bucket.example.com/dir/dockster-1.tar.gz", nil)
	if err != nil {
		t.Fatal(err)
	}
	SignV4(req, "key", "secret", "eu-central-1", "s3", "deadbeef", time.Now())

	if req.Header.Get("X-Amz-Content-Sha256") != "deadbeef" {
		t.Errorf("не проставлен x-amz-content-sha256: %q", req.Header.Get("X-Amz-Content-Sha256"))
	}
	auth := req.Header.Get("Authorization")
	if !strings.Contains(auth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") {
		t.Errorf("хеш тела не попал в подписанные заголовки: %s", auth)
	}
	if !strings.Contains(auth, "/eu-central-1/s3/aws4_request") {
		t.Errorf("неверная область действия ключа: %s", auth)
	}
}

func TestURIEscape(t *testing.T) {
	cases := map[string]string{
		"simple":          "simple",
		"a b":             "a%20b",
		"tilde~dot.":      "tilde~dot.",
		"слэш/внутри":     "%D1%81%D0%BB%D1%8D%D1%88%2F%D0%B2%D0%BD%D1%83%D1%82%D1%80%D0%B8",
		"plus+and=equals": "plus%2Band%3Dequals",
	}
	for in, want := range cases {
		if got := uriEscape(in); got != want {
			t.Errorf("uriEscape(%q) = %q, ожидалось %q", in, got, want)
		}
	}
	// В пути объекта слэши остаются разделителями.
	if got := escapeKeyPath("dir/sub dir/file.tar.gz"); got != "dir/sub%20dir/file.tar.gz" {
		t.Errorf("escapeKeyPath = %q", got)
	}
}

func TestCanonicalQuerySorted(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet,
		"https://example.com/?prefix=backups%2F&list-type=2&max-keys=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "list-type=2&max-keys=1&prefix=backups%2F"
	if got := canonicalQuery(req); got != want {
		t.Errorf("canonicalQuery = %q, ожидалось %q", got, want)
	}
}
