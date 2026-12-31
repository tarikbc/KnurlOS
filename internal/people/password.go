package people

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// The values of argon2id: 19 MB of memory, two rounds, one thread. They are
// saved with each password, so a later version can make them higher.
const (
	argonMemory  = 19456
	argonTime    = 2
	argonThreads = 1
	saltSize     = 16
	hashSize     = 32
)

var idKey = argon2.IDKey

// noPassword is what we compare with when the name is unknown, so that the
// answer takes the same time. No password gives this result.
var noPassword = encode(make([]byte, saltSize), make([]byte, hashSize))

func encode(salt, hash []byte) string {
	b := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		b.EncodeToString(salt), b.EncodeToString(hash))
}

// calculate waits for a free place first. Each calculation takes 19 MB, so only
// a few may run at the same time.
func (s *Store) calculate(ctx context.Context, secret string, salt []byte, memory, time uint32, threads uint8, size uint32) ([]byte, error) {
	select {
	case s.work <- struct{}{}:
		defer func() { <-s.work }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return idKey([]byte(secret), salt, time, memory, threads, size), nil
}

func (s *Store) hash(ctx context.Context, secret string) (string, error) {
	salt := make([]byte, saltSize)
	rand.Read(salt)
	h, err := s.calculate(ctx, secret, salt, argonMemory, argonTime, argonThreads, hashSize)
	if err != nil {
		return "", err
	}
	return encode(salt, h), nil
}

func (s *Store) matches(ctx context.Context, saved, secret string) (bool, error) {
	part := strings.Split(saved, "$")
	if len(part) != 6 {
		return false, fmt.Errorf("a saved password has %d parts", len(part))
	}
	var memory, time uint32
	var threads uint8
	if _, err := fmt.Sscanf(part[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false, fmt.Errorf("a saved password: %w", err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(part[4])
	if err != nil {
		return false, fmt.Errorf("a saved password: %w", err)
	}
	want, err := base64.RawStdEncoding.DecodeString(part[5])
	if err != nil {
		return false, fmt.Errorf("a saved password: %w", err)
	}
	got, err := s.calculate(ctx, secret, salt, memory, time, threads, uint32(len(want)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
