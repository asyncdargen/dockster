package store

import (
	"encoding/json"
	"testing"
)

// Записи, сделанные до появления флага, обязаны читаться как включённые:
// иначе первое же обновление вырубило бы все переменные разом.
func TestEnvVarLegacyRecordsStayEnabled(t *testing.T) {
	list := decodeEnv(`[{"key":"A","value":"1","secret":false},
		{"key":"B","value":"2","enabled":false},
		{"key":"C","value":"3","enabled":true}]`)

	if len(list) != 3 {
		t.Fatalf("прочитано %d переменных, ожидалось 3", len(list))
	}
	if !list[0].Enabled {
		t.Fatal("переменная без флага должна считаться включённой")
	}
	if list[1].Enabled {
		t.Fatal("явное enabled=false не сохранилось")
	}
	if !list[2].Enabled {
		t.Fatal("явное enabled=true не сохранилось")
	}
}

func TestEnvVarMarshalKeepsFlag(t *testing.T) {
	b, err := json.Marshal(EnvVar{Key: "A", Value: "1", Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	var back EnvVar
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Enabled {
		t.Fatalf("флаг потерян при сериализации: %s", b)
	}
}
