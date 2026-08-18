// Package backup описывает формат резервной копии и способы её доставки наружу.
//
// Копия — это один tar.gz на прогон. Первым в архиве всегда лежит manifest.json:
// по нему видно, что внутри, ещё до распаковки, и восстановление может проверить
// совместимость, не читая архив до конца.
//
//	manifest.json
//	config/dockster.db        — снимок базы (VACUUM INTO)
//	config/projects.tar.gz    — каталоги стеков: compose и .env
//	volumes/<узел>/<том>.tar.gz
package backup

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ManifestName — имя файла манифеста внутри архива.
const ManifestName = "manifest.json"

// FormatVersion — версия формата архива. Растёт, когда старый Dockster уже не
// сможет корректно разложить копию обратно.
const FormatVersion = 1

// Пути внутри архива фиксированы: восстановление ищет их по именам.
const (
	PathDatabase = "config/dockster.db"
	PathProjects = "config/projects.tar.gz"
	VolumesDir   = "volumes"
)

// VolumeEntry — один том стека внутри копии.
type VolumeEntry struct {
	// Node — slug узла, с которого снят том; NodeID помогает найти узел,
	// если slug успели переименовать.
	Node   string `json:"node"`
	NodeID int64  `json:"node_id"`
	Name   string `json:"name"`
	// Project — compose-проект, которому том принадлежит. По нему восстановление
	// понимает, какой стек нужно погасить перед распаковкой.
	Project string `json:"project"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256,omitempty"`
}

// StackEntry — стек на момент снятия копии; нужен только для человека,
// который смотрит на список копий и решает, откуда откатываться.
type StackEntry struct {
	Space   string `json:"space"`
	Stack   string `json:"stack"`
	Project string `json:"project"`
	Node    string `json:"node"`
}

// ConfigEntry — часть копии с конфигурацией.
type ConfigEntry struct {
	Database     string `json:"database,omitempty"`
	DatabaseSize int64  `json:"database_size,omitempty"`
	Projects     string `json:"projects,omitempty"`
	ProjectsSize int64  `json:"projects_size,omitempty"`
}

// Manifest — оглавление копии.
type Manifest struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	// Dockster — версия панели, снявшей копию.
	Dockster string `json:"dockster_version"`
	// Destination — имя назначения, куда копия уехала.
	Destination string `json:"destination"`
	Hostname    string `json:"hostname,omitempty"`

	HasConfig  bool `json:"has_config"`
	HasVolumes bool `json:"has_volumes"`

	Config  *ConfigEntry  `json:"config,omitempty"`
	Volumes []VolumeEntry `json:"volumes"`
	Stacks  []StackEntry  `json:"stacks"`

	TotalSize int64 `json:"total_size"`
}

// VolumePath возвращает путь тома внутри архива.
func VolumePath(nodeSlug, volume string) string {
	slug := strings.TrimSpace(nodeSlug)
	if slug == "" {
		slug = "master"
	}
	return fmt.Sprintf("%s/%s/%s.tar.gz", VolumesDir, slug, volume)
}

// Encode сериализует манифест для записи в архив.
func (m Manifest) Encode() ([]byte, error) {
	if m.Volumes == nil {
		m.Volumes = []VolumeEntry{}
	}
	if m.Stacks == nil {
		m.Stacks = []StackEntry{}
	}
	return json.MarshalIndent(m, "", "  ")
}

// ParseManifest читает манифест и проверяет, что копия вообще пригодна к разбору.
func ParseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("манифест не читается: %w", err)
	}
	if m.Version <= 0 {
		return Manifest{}, fmt.Errorf("в манифесте не указана версия формата")
	}
	// Копия, снятая более новой панелью, могла содержать то, чего мы не знаем,
	// — раскладывать её вслепую опаснее, чем отказаться.
	if m.Version > FormatVersion {
		return Manifest{}, fmt.Errorf("копия снята более новой версией Dockster (формат %d, поддерживается %d)",
			m.Version, FormatVersion)
	}
	if !m.HasConfig && !m.HasVolumes {
		return Manifest{}, fmt.Errorf("копия пуста: в ней нет ни конфигурации, ни томов")
	}
	if m.Volumes == nil {
		m.Volumes = []VolumeEntry{}
	}
	if m.Stacks == nil {
		m.Stacks = []StackEntry{}
	}
	return m, nil
}

// ArtifactName формирует имя файла копии. Время в имени — единственный носитель
// даты для назначений, которые не отдают время изменения файла (SFTP).
func ArtifactName(t time.Time) string {
	return "dockster-" + t.UTC().Format("20060102-150405") + ".tar.gz"
}

// TimeFromName вытаскивает время снятия копии из имени файла.
func TimeFromName(name string) (time.Time, bool) {
	base := name
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if !strings.HasPrefix(base, "dockster-") || !strings.HasSuffix(base, ".tar.gz") {
		return time.Time{}, false
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(base, "dockster-"), ".tar.gz")
	t, err := time.Parse("20060102-150405", stamp)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}
