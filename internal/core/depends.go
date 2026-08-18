package core

import (
	"regexp"
	"sort"
	"strings"

	"github.com/dargen/dockster/internal/composer"
	"github.com/dargen/dockster/internal/store"
)

// Зависимости между стеками нигде не объявлены: compose знает только про depends_on
// внутри одного проекта. Зато стеки находят друг друга по сетевым именам вида
// `<стек>-<сервис>` — их Dockster сам и раздаёт. Значит, упоминание такого имени
// в compose-файле или переменных другого стека и есть зависимость.

// stackRefs — имена, по которым к стеку обращаются соседи.
func stackRefs(st *store.Stack) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(strings.ToLower(v))
		if len(v) < 3 || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, svc := range composer.ServiceNames(st.Compose) {
		add(composer.ServiceTarget(st.Slug, svc))
	}
	return out
}

// stackText — всё, где стек может сослаться на соседа.
func stackText(st *store.Stack) string {
	var sb strings.Builder
	sb.WriteString(st.Compose)
	for _, v := range st.Env {
		if !v.Enabled {
			continue // выключенная переменная зависимости не создаёт
		}
		sb.WriteByte('\n')
		sb.WriteString(v.Key)
		sb.WriteByte('=')
		sb.WriteString(v.Value)
	}
	return strings.ToLower(sb.String())
}

// wordAt проверяет, что имя встречается как отдельное слово, а не куском другого.
func wordAt(text, word string) bool {
	idx := 0
	for {
		i := strings.Index(text[idx:], word)
		if i < 0 {
			return false
		}
		i += idx
		before := byte(' ')
		if i > 0 {
			before = text[i-1]
		}
		after := byte(' ')
		if i+len(word) < len(text) {
			after = text[i+len(word)]
		}
		if !isWordByte(before) && !isWordByte(after) {
			return true
		}
		idx = i + len(word)
	}
}

func isWordByte(b byte) bool {
	return b == '-' || b == '_' || b == '.' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// StackDependency — кто от кого зависит внутри выбранного набора стеков.
type StackDependency struct {
	StackID   int64   `json:"stack_id"`
	DependsOn []int64 `json:"depends_on"`
}

// dependencies строит граф: ключ — стек, значение — стеки, которые должны переехать раньше.
func dependencies(stacks []*store.Stack) map[int64][]int64 {
	refs := make(map[int64][]string, len(stacks))
	texts := make(map[int64]string, len(stacks))
	for _, st := range stacks {
		refs[st.ID] = stackRefs(st)
		texts[st.ID] = stackText(st)
	}
	deps := map[int64][]int64{}
	for _, st := range stacks {
		for _, other := range stacks {
			if other.ID == st.ID {
				continue
			}
			for _, ref := range refs[other.ID] {
				if wordAt(texts[st.ID], ref) {
					deps[st.ID] = append(deps[st.ID], other.ID)
					break
				}
			}
		}
	}
	return deps
}

// orderStacks расставляет стеки так, чтобы зависимости переезжали первыми.
// Циклы не считаются ошибкой: такие стеки просто остаются в исходном порядке,
// а вызывающий получает о них предупреждение.
func orderStacks(stacks []*store.Stack) ([]*store.Stack, map[int64][]int64, []string) {
	deps := dependencies(stacks)
	byID := map[int64]*store.Stack{}
	for _, st := range stacks {
		byID[st.ID] = st
	}

	// Kahn: сначала стеки, у которых нет невыполненных зависимостей.
	remaining := map[int64]map[int64]bool{}
	for _, st := range stacks {
		set := map[int64]bool{}
		for _, d := range deps[st.ID] {
			if _, ok := byID[d]; ok {
				set[d] = true
			}
		}
		remaining[st.ID] = set
	}

	var out []*store.Stack
	done := map[int64]bool{}
	var warnings []string

	for len(out) < len(stacks) {
		var ready []*store.Stack
		for _, st := range stacks {
			if done[st.ID] {
				continue
			}
			ok := true
			for d := range remaining[st.ID] {
				if !done[d] {
					ok = false
					break
				}
			}
			if ok {
				ready = append(ready, st)
			}
		}
		if len(ready) == 0 {
			// Кольцевая зависимость: добираем остаток в исходном порядке.
			var stuck []string
			for _, st := range stacks {
				if !done[st.ID] {
					stuck = append(stuck, st.Name)
					done[st.ID] = true
					out = append(out, st)
				}
			}
			warnings = append(warnings,
				"кольцевая зависимость между стеками: "+strings.Join(stuck, ", ")+
					" — порядок переноса выбран произвольно")
			break
		}
		sort.Slice(ready, func(i, j int) bool { return ready[i].Name < ready[j].Name })
		for _, st := range ready {
			done[st.ID] = true
			out = append(out, st)
		}
	}
	return out, deps, warnings
}

// composeDependsOn вытаскивает depends_on внутри одного стека — для показа в плане.
var dependsOnRe = regexp.MustCompile(`(?m)^\s*depends_on:`)

// hasInternalDeps сообщает, есть ли в стеке зависимости между сервисами.
// Их соблюдает сам docker compose, поэтому в плане переноса это просто пометка.
func hasInternalDeps(st *store.Stack) bool {
	return dependsOnRe.MatchString(st.Compose)
}
