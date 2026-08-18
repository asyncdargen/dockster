package core

import (
	"strings"
	"testing"

	"github.com/dargen/dockster/internal/store"
)

func stack(id int64, name, slug, compose string, env ...string) *store.Stack {
	st := &store.Stack{ID: id, Name: name, Slug: slug, Compose: compose}
	for i := 0; i+1 < len(env); i += 2 {
		st.Env = append(st.Env, store.EnvVar{Key: env[i], Value: env[i+1], Enabled: true})
	}
	return st
}

func names(list []*store.Stack) string {
	var out []string
	for _, st := range list {
		out = append(out, st.Slug)
	}
	return strings.Join(out, ",")
}

func TestOrderStacksPutsDependenciesFirst(t *testing.T) {
	db := stack(1, "База", "postgres", "services:\n  db:\n    image: postgres:16\n")
	app := stack(2, "Приложение", "shop", "services:\n  web:\n    image: nginx\n",
		"DATABASE_URL", "postgres://user@postgres-db:5432/shop")

	// Приложение ходит к базе по её сетевому имени, значит база едет первой.
	ordered, deps, warnings := orderStacks([]*store.Stack{app, db})
	if got := names(ordered); got != "postgres,shop" {
		t.Fatalf("порядок переноса = %s, ожидался postgres,shop", got)
	}
	if len(deps[app.ID]) != 1 || deps[app.ID][0] != db.ID {
		t.Fatalf("зависимость приложения от базы не найдена: %v", deps)
	}
	if len(warnings) != 0 {
		t.Fatalf("лишние предупреждения: %v", warnings)
	}
}

func TestOrderStacksIgnoresUnrelated(t *testing.T) {
	a := stack(1, "A", "alpha", "services:\n  web:\n    image: nginx\n")
	b := stack(2, "B", "beta", "services:\n  web:\n    image: nginx\n")
	ordered, deps, _ := orderStacks([]*store.Stack{b, a})
	if len(deps) != 0 {
		t.Fatalf("зависимостей быть не должно: %v", deps)
	}
	// Независимые стеки упорядочиваются по названию — порядок стабилен.
	if got := names(ordered); got != "alpha,beta" {
		t.Fatalf("порядок = %s, ожидался alpha,beta", got)
	}
}

func TestOrderStacksSurvivesCycle(t *testing.T) {
	a := stack(1, "A", "alpha", "services:\n  web:\n    image: nginx\n",
		"PEER", "http://beta-web:8080")
	b := stack(2, "B", "beta", "services:\n  web:\n    image: nginx\n",
		"PEER", "http://alpha-web:8080")

	ordered, _, warnings := orderStacks([]*store.Stack{a, b})
	if len(ordered) != 2 {
		t.Fatalf("в порядке должно остаться два стека, получено %d", len(ordered))
	}
	if len(warnings) == 0 {
		t.Fatal("о кольцевой зависимости нужно предупредить")
	}
}

func TestRefsMatchWholeWordsOnly(t *testing.T) {
	// «shop-web» не должен срабатывать на «shop-webhook».
	owner := stack(1, "Магазин", "shop", "services:\n  web:\n    image: nginx\n")
	other := stack(2, "Хуки", "hooks", "services:\n  h:\n    image: nginx\n",
		"URL", "http://shop-webhook:8080")
	_, deps, _ := orderStacks([]*store.Stack{owner, other})
	if len(deps[other.ID]) != 0 {
		t.Fatalf("ложная зависимость по подстроке: %v", deps)
	}
}

func TestHasInternalDeps(t *testing.T) {
	with := stack(1, "A", "a", "services:\n  web:\n    image: nginx\n    depends_on:\n      - db\n")
	without := stack(2, "B", "b", "services:\n  web:\n    image: nginx\n")
	if !hasInternalDeps(with) {
		t.Fatal("depends_on не распознан")
	}
	if hasInternalDeps(without) {
		t.Fatal("depends_on найден там, где его нет")
	}
}
