package core

import "strings"

// Раскрытие ссылок внутри значений переменных: `${DATABASE_HOST}:${DATABASE_PORT}`
// превращается в готовую строку ещё до того, как файл уедет docker compose.
//
// Сам compose так не умеет: подстановки в `.env` он не разворачивает, значение
// уходит в контейнер как есть. Поэтому склейку делает Dockster — и переменная
// стека может ссылаться на переменную пространства, а не дублировать её значение.

// maxExpandPasses ограничивает глубину: ссылки допускают цепочки, но взаимная
// пара `A=${B}` / `B=${A}` иначе крутилась бы вечно.
const maxExpandPasses = 10

// expandEnv разворачивает ссылки во всех значениях. Неизвестное имя остаётся
// как есть — это может быть подстановка, которую подставит сам compose.
func expandEnv(env map[string]string) map[string]string {
	for pass := 0; pass < maxExpandPasses; pass++ {
		changed := false
		for k, v := range env {
			if !strings.Contains(v, "$") {
				continue
			}
			// Ссылка на саму себя развернулась бы в бесконечную вложенность.
			next := expandValue(v, env, k)
			if next != v {
				env[k] = next
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return env
}

// ExpandValue разворачивает одну строку по набору переменных — им пользуется
// предпросмотр в интерфейсе.
func ExpandValue(value string, env map[string]string) string {
	out := value
	for pass := 0; pass < maxExpandPasses; pass++ {
		next := expandValue(out, env, "")
		if next == out {
			break
		}
		out = next
	}
	return out
}

// expandValue делает один проход по строке. self — имя переменной, значение
// которой раскрывается: ссылка на себя пропускается.
func expandValue(value string, env map[string]string, self string) string {
	var sb strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c != '$' {
			sb.WriteByte(c)
			continue
		}
		// `$$` — экранированный доллар, его разворачивает уже compose.
		if i+1 < len(value) && value[i+1] == '$' {
			sb.WriteString("$$")
			i++
			continue
		}
		name, def, hasDef, end := parseRef(value, i)
		if name == "" {
			sb.WriteByte(c)
			continue
		}
		val, ok := env[name]
		switch {
		case name == self:
			sb.WriteString(value[i:end]) // ссылка на себя остаётся текстом
		case ok && val != "":
			sb.WriteString(val)
		case hasDef:
			sb.WriteString(def)
		case ok:
			// Переменная есть, но пустая: подстановка даёт пустоту.
		default:
			sb.WriteString(value[i:end])
		}
		i = end - 1
	}
	return sb.String()
}

// parseRef читает ссылку, начинающуюся с `$` в позиции start, и возвращает имя,
// значение по умолчанию и индекс за концом ссылки.
func parseRef(s string, start int) (name, def string, hasDef bool, end int) {
	i := start + 1
	if i >= len(s) {
		return "", "", false, start + 1
	}
	if s[i] != '{' {
		// Короткая форма `$NAME`.
		j := i
		for j < len(s) && isNameByte(s[j]) {
			j++
		}
		if j == i {
			return "", "", false, start + 1
		}
		return s[i:j], "", false, j
	}
	// Форма `${NAME}` с необязательным умолчанием; вложенные скобки учитываем,
	// чтобы `${A:-${B}}` не оборвалось на первой закрывающей.
	depth := 1
	j := i + 1
	for ; j < len(s); j++ {
		if s[j] == '{' {
			depth++
		} else if s[j] == '}' {
			depth--
			if depth == 0 {
				break
			}
		}
	}
	if j >= len(s) {
		return "", "", false, start + 1
	}
	body := s[i+1 : j]
	end = j + 1

	if p := strings.Index(body, ":-"); p >= 0 {
		return body[:p], body[p+2:], true, end
	}
	if p := strings.Index(body, ":?"); p > 0 {
		return body[:p], "", false, end
	}
	if p := strings.Index(body, "-"); p > 0 {
		return body[:p], body[p+1:], true, end
	}
	if !validName(body) {
		return "", "", false, start + 1
	}
	return body, "", false, end
}

func isNameByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isNameByte(s[i]) {
			return false
		}
	}
	return true
}
