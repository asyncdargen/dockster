package core

import (
	"testing"

	"github.com/dargen/dockster/internal/store"
)

func TestMergeEnvSkipsDisabled(t *testing.T) {
	space := []store.EnvVar{
		{Key: "SHARED", Value: "space", Enabled: true},
		{Key: "OFF", Value: "space", Enabled: false},
	}
	stack := []store.EnvVar{
		{Key: "SHARED", Value: "stack", Enabled: true},
		{Key: "LOCAL", Value: "1", Enabled: false},
	}

	got := mergeEnv(space, stack)
	if got["SHARED"] != "stack" {
		t.Fatalf("переменная стека должна перекрывать пространство: %v", got)
	}
	if _, ok := got["OFF"]; ok {
		t.Fatal("выключенная переменная пространства попала в окружение")
	}
	if _, ok := got["LOCAL"]; ok {
		t.Fatal("выключенная переменная стека попала в окружение")
	}
}

func TestNormalizeEnvKeepsFlag(t *testing.T) {
	out := normalizeEnv([]store.EnvVar{
		{Key: "a-b", Value: "1", Enabled: true},
		{Key: "OFF", Value: "2", Enabled: false},
	})
	if len(out) != 2 {
		t.Fatalf("нормализация потеряла переменные: %v", out)
	}
	if out[0].Key != "a_b" || !out[0].Enabled {
		t.Fatalf("ключ или флаг искажены: %+v", out[0])
	}
	if out[1].Enabled {
		t.Fatalf("выключенная переменная включилась: %+v", out[1])
	}
}
