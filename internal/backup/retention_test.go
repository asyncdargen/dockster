package backup

import (
	"testing"
	"time"
)

var now = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// sample строит копии «n суток назад» — по одной на каждый указанный возраст.
func sample(ageDays ...int) []Artifact {
	out := make([]Artifact, 0, len(ageDays))
	for _, d := range ageDays {
		t := now.AddDate(0, 0, -d)
		out = append(out, Artifact{Name: ArtifactName(t), Size: 1 << 20, CreatedAt: t})
	}
	return out
}

func names(list []Artifact) map[string]bool {
	out := map[string]bool{}
	for _, a := range list {
		out[a.Name] = true
	}
	return out
}

func TestRetentionEmptyKeepsEverything(t *testing.T) {
	list := sample(0, 1, 40, 100)
	if got := (Retention{}).Plan(list, now); len(got) != 0 {
		t.Errorf("без правил ничего удалять нельзя, а выбрано %d", len(got))
	}
}

func TestRetentionByCount(t *testing.T) {
	list := sample(0, 1, 2, 3, 4)
	got := Retention{KeepCount: 3}.Plan(list, now)
	if len(got) != 2 {
		t.Fatalf("под удаление попало %d копий, ожидалось 2", len(got))
	}
	del := names(got)
	if !del[ArtifactName(now.AddDate(0, 0, -3))] || !del[ArtifactName(now.AddDate(0, 0, -4))] {
		t.Errorf("удалять нужно самые старые копии, а выбраны: %v", del)
	}
}

func TestRetentionByAge(t *testing.T) {
	list := sample(0, 5, 20, 45)
	got := Retention{KeepDays: 30}.Plan(list, now)
	if len(got) != 1 {
		t.Fatalf("под удаление попало %d копий, ожидалась 1", len(got))
	}
	if got[0].Name != ArtifactName(now.AddDate(0, 0, -45)) {
		t.Errorf("удалена не та копия: %s", got[0].Name)
	}
}

// Правила складываются: копия уходит, если нарушает хотя бы одно.
func TestRetentionBothRules(t *testing.T) {
	list := sample(0, 1, 2, 60)
	got := Retention{KeepDays: 30, KeepCount: 2}.Plan(list, now)
	del := names(got)
	if len(del) != 2 {
		t.Fatalf("под удаление попало %d копий, ожидалось 2: %v", len(del), del)
	}
	if !del[ArtifactName(now.AddDate(0, 0, -2))] || !del[ArtifactName(now.AddDate(0, 0, -60))] {
		t.Errorf("выбраны не те копии: %v", del)
	}
}

// Даже самая жёсткая политика не должна оставлять назначение пустым.
func TestRetentionKeepsNewest(t *testing.T) {
	list := sample(100, 200)
	got := Retention{KeepDays: 1, KeepCount: 1}.Plan(list, now)
	if len(got) != 1 {
		t.Fatalf("под удаление попало %d копий, ожидалась 1", len(got))
	}
	if got[0].Name != ArtifactName(now.AddDate(0, 0, -200)) {
		t.Errorf("свежую копию удалять нельзя, а выбрана %s", got[0].Name)
	}

	single := sample(365)
	if n := (Retention{KeepDays: 1, KeepCount: 1}).Plan(single, now); len(n) != 0 {
		t.Errorf("единственную копию удалять нельзя, а выбрано %d", len(n))
	}
}

func TestArtifactNameRoundTrip(t *testing.T) {
	stamp := time.Date(2026, 3, 10, 4, 5, 6, 0, time.UTC)
	name := ArtifactName(stamp)
	if name != "dockster-20260310-040506.tar.gz" {
		t.Fatalf("имя копии: %s", name)
	}
	got, ok := TimeFromName(name)
	if !ok || !got.Equal(stamp) {
		t.Errorf("разбор имени дал %v (ok=%v)", got, ok)
	}
	if _, ok := TimeFromName("readme.txt"); ok {
		t.Error("посторонний файл принят за копию")
	}
}
