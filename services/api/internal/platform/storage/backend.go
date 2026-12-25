package storage

import (
	"context"
	"fmt"
	"io"
	"strings"
)

const (
	DriverVolume = "volume"
	DriverBucket = "bucket"
	DriverAuto   = "auto"
)

type Backend interface {
	Put(ctx context.Context, r io.Reader) (key string, sha256Hex string, size int64, err error)
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Stat(ctx context.Context, key string) (size int64, err error)
	Verify(ctx context.Context, key string) error
	Delete(ctx context.Context, key string) error
	Root() string
}

type Choice struct {
	Backend Backend
	Driver  string
	Reason  string
}

type Target struct {
	Driver  string
	Root    string
	Prefix  string
	MaxSize int64
	Bucket  BucketConfig
}

func OpenBackend(target Target) (Choice, error) {
	switch strings.ToLower(strings.TrimSpace(target.Driver)) {
	case "", DriverVolume:
		store, err := New(target.Root, target.MaxSize)
		if err != nil {
			return Choice{}, err
		}
		return Choice{Backend: store, Driver: DriverVolume, Reason: "driver escolhido na configuração"}, nil

	case DriverBucket:
		store, err := newBucketFor(target)
		if err != nil {
			return Choice{}, err
		}
		return Choice{Backend: store, Driver: DriverBucket, Reason: "driver escolhido na configuração"}, nil

	case DriverAuto:
		if target.Bucket.Endpoint != "" {
			store, err := newBucketFor(target)
			if err == nil {
				return Choice{Backend: store, Driver: DriverBucket,
					Reason: "credenciais de bucket presentes na configuração"}, nil
			}
			fallback, volumeErr := New(target.Root, target.MaxSize)
			if volumeErr != nil {
				return Choice{}, fmt.Errorf("bucket indisponível (%v) e volume também: %w", err, volumeErr)
			}
			return Choice{Backend: fallback, Driver: DriverVolume,
				Reason: "bucket inválido (" + err.Error() + "): usando o volume"}, nil
		}
		store, err := New(target.Root, target.MaxSize)
		if err != nil {
			return Choice{}, fmt.Errorf("nenhum bucket configurado e volume indisponível: %w", err)
		}
		return Choice{Backend: store, Driver: DriverVolume,
			Reason: "nenhuma credencial de bucket configurada"}, nil

	default:
		return Choice{}, fmt.Errorf("driver de armazenamento %q desconhecido: use volume, bucket ou auto", target.Driver)
	}
}

func newBucketFor(target Target) (*BucketStore, error) {
	cfg := target.Bucket
	cfg.Prefix = target.Prefix
	return NewBucket(cfg, target.MaxSize)
}

var (
	_ Backend = (*Store)(nil)
	_ Backend = (*BucketStore)(nil)
)
