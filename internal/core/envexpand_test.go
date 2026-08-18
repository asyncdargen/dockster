package core

import (
	"testing"

	"github.com/dargen/dockster/internal/store"
)

func TestExpandComposite(t *testing.T) {
	got := mergeEnv(
		[]store.EnvVar{
			{Key: "DATABASE_HOST", Value: "postgres-db", Enabled: true},
			{Key: "DATABASE_PORT", Value: "5432", Enabled: true},
		},
		[]store.EnvVar{
			{Key: "DSN", Value: "postgres://${DATABASE_HOST}:${DATABASE_PORT}/shop", Enabled: true},
			{Key: "CHAIN", Value: "${DSN}?sslmode=disable", Enabled: true},
		},
	)

	if got["DSN"] != "postgres://postgres-db:5432/shop" {
		t.Fatalf("склейка из переменных пространства: %q", got["DSN"])
	}
	if got["CHAIN"] != "postgres://postgres-db:5432/shop?sslmode=disable" {
		t.Fatalf("цепочка ссылок: %q", got["CHAIN"])
	}
}

func TestExpandEdgeCases(t *testing.T) {
	env := map[string]string{
		"HOST":  "example.com",
		"EMPTY": "",
	}
	cases := []struct{ in, want string }{
		{"${HOST}", "example.com"},
		{"$HOST/path", "example.com/path"},
		{"${MISSING}", "${MISSING}"},         // неизвестное отдаём compose как есть
		{"${MISSING:-fallback}", "fallback"}, // умолчание
		{"${EMPTY:-fallback}", "fallback"},   // пустое значение — тоже повод для умолчания
		{"${EMPTY}x", "x"},                   // пустая переменная просто исчезает
		{"$$HOST", "$$HOST"},                 // экранированный доллар не наш
		{"цена 100$", "цена 100$"},           // одинокий доллар не ломает строку
		{"${HOST}:${MISSING:-8080}", "example.com:8080"},
	}
	for _, c := range cases {
		if got := ExpandValue(c.in, env); got != c.want {
			t.Errorf("ExpandValue(%q) = %q, ожидалось %q", c.in, got, c.want)
		}
	}
}

// Взаимные ссылки не должны вешать раскрытие.
func TestExpandCycleTerminates(t *testing.T) {
	got := mergeEnv([]store.EnvVar{
		{Key: "A", Value: "${B}", Enabled: true},
		{Key: "B", Value: "${A}", Enabled: true},
		{Key: "SELF", Value: "${SELF}/x", Enabled: true},
	})
	if got["SELF"] != "${SELF}/x" {
		t.Fatalf("ссылка на себя должна остаться текстом: %q", got["SELF"])
	}
	if got["A"] == "" || got["B"] == "" {
		t.Fatalf("взаимные ссылки потеряли значения: %v", got)
	}
}
