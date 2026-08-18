package backup

import (
	"sort"
	"time"
)

// Retention — политика очистки назначения: держать не больше KeepCount копий
// и удалять всё старше KeepDays суток. Ноль в любом поле выключает своё правило.
type Retention struct {
	KeepDays  int `json:"keep_days"`
	KeepCount int `json:"keep_count"`
}

// Empty сообщает, что чистить нечего: правил нет.
func (r Retention) Empty() bool { return r.KeepDays <= 0 && r.KeepCount <= 0 }

// Plan выбирает копии на удаление. Самая свежая копия не удаляется никогда:
// назначение с политикой «хранить 1 день» не должно однажды оказаться пустым.
func (r Retention) Plan(list []Artifact, now time.Time) []Artifact {
	if r.Empty() || len(list) <= 1 {
		return nil
	}
	sorted := append([]Artifact(nil), list...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].Name > sorted[j].Name
		}
		return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
	})

	var out []Artifact
	for i, a := range sorted {
		if i == 0 {
			continue // самую свежую копию оставляем всегда
		}
		tooMany := r.KeepCount > 0 && i >= r.KeepCount
		tooOld := r.KeepDays > 0 && !a.CreatedAt.IsZero() &&
			now.Sub(a.CreatedAt) > time.Duration(r.KeepDays)*24*time.Hour
		if tooMany || tooOld {
			out = append(out, a)
		}
	}
	return out
}
