package backup

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// Типы назначений.
const (
	TypeSFTP  = "sftp"
	TypeS3    = "s3"
	TypeLocal = "local"
)

// Artifact — одна копия, лежащая в назначении.
type Artifact struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// Destination — куда Dockster складывает копии. Реализации намеренно простые:
// положить, прочитать, перечислить, удалить — больше от хранилища ничего не нужно.
type Destination interface {
	// Check проверяет, что до хранилища есть доступ и в него можно писать.
	Check(ctx context.Context) error
	// Put заливает копию. size нужен хранилищам, которым важна длина тела (S3, SFTP).
	Put(ctx context.Context, name string, size int64, r io.Reader) error
	Get(ctx context.Context, name string) (io.ReadCloser, error)
	List(ctx context.Context) ([]Artifact, error)
	Delete(ctx context.Context, name string) error
}

// Spec — настройки назначения. Секреты помечены json:"-": наружу они не уезжают,
// в хранилище попадают через отдельный тип-обёртку (см. store.backupDestWire).
type Spec struct {
	Type string `json:"type"`

	// SFTP/SSH
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	User       string `json:"user,omitempty"`
	Password   string `json:"-"`
	PrivateKey string `json:"-"`
	// Dir — каталог на удалённой машине (SFTP) либо на этой (local).
	Dir string `json:"dir,omitempty"`

	// S3 и совместимые
	Endpoint  string `json:"endpoint,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Region    string `json:"region,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"-"`
	Prefix    string `json:"prefix,omitempty"`
	// PathStyle — адресация вида endpoint/bucket/key; так работает minio.
	PathStyle bool `json:"path_style,omitempty"`
}

// HasPassword и HasKeys показывают наличие секретов, не раскрывая их значения.
func (s Spec) HasPassword() bool   { return s.Password != "" }
func (s Spec) HasPrivateKey() bool { return s.PrivateKey != "" }
func (s Spec) HasSecretKey() bool  { return s.SecretKey != "" }

// Validate проверяет настройки до того, как ими попробуют воспользоваться.
func (s Spec) Validate() error {
	switch s.Type {
	case TypeSFTP:
		if strings.TrimSpace(s.Host) == "" {
			return fmt.Errorf("укажите адрес машины")
		}
		if strings.TrimSpace(s.User) == "" {
			return fmt.Errorf("укажите пользователя")
		}
		if s.Password == "" && s.PrivateKey == "" {
			return fmt.Errorf("укажите пароль или приватный ключ")
		}
		if strings.TrimSpace(s.Dir) == "" {
			return fmt.Errorf("укажите каталог, куда складывать архивы")
		}
	case TypeS3:
		if strings.TrimSpace(s.Bucket) == "" {
			return fmt.Errorf("укажите bucket")
		}
		if strings.TrimSpace(s.AccessKey) == "" || s.SecretKey == "" {
			return fmt.Errorf("укажите ключи доступа")
		}
		if strings.TrimSpace(s.Region) == "" && strings.TrimSpace(s.Endpoint) == "" {
			return fmt.Errorf("укажите регион или endpoint")
		}
	case TypeLocal:
		if strings.TrimSpace(s.Dir) == "" {
			return fmt.Errorf("укажите каталог")
		}
	default:
		return fmt.Errorf("неизвестный тип назначения: %s", s.Type)
	}
	return nil
}

// New собирает назначение по настройкам.
func New(spec Spec) (Destination, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	switch spec.Type {
	case TypeSFTP:
		return newSFTP(spec), nil
	case TypeS3:
		return newS3(spec)
	case TypeLocal:
		return newLocalDir(spec), nil
	}
	return nil, fmt.Errorf("неизвестный тип назначения: %s", spec.Type)
}

// Title — короткое человекочитаемое описание, куда именно едут копии.
func (s Spec) Title() string {
	switch s.Type {
	case TypeSFTP:
		port := s.Port
		if port <= 0 {
			port = 22
		}
		return fmt.Sprintf("%s@%s:%d %s", s.User, s.Host, port, s.Dir)
	case TypeS3:
		host := s.Endpoint
		if host == "" {
			host = "s3." + s.Region + ".amazonaws.com"
		}
		return strings.TrimSuffix(host, "/") + "/" + s.Bucket + "/" + strings.Trim(s.Prefix, "/")
	case TypeLocal:
		return s.Dir
	}
	return s.Type
}

// isArtifact отсеивает посторонние файлы в каталоге назначения.
func isArtifact(name string) bool {
	return strings.HasPrefix(name, "dockster-") && strings.HasSuffix(name, ".tar.gz")
}
