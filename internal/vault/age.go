package vault

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"filippo.io/age"
	log "github.com/gwillem/go-simplelog"
	"github.com/gwillem/whip/internal/fsutil"
)

const (
	ageEnv       = "WHIP_KEY"
	ageEnvScript = ".whip/secret.sh"
)

// headerGPG = []byte{0x85, 0x01, 0x8C, 0x03, 0x93, 0xE5, 0x4C, 0x74, 0x67, 0x58, 0x3E, 0x45}
var headerAge = []byte{
	0x61, 0x67, 0x65, 0x2d, 0x65, 0x6e, 0x63, 0x72,
	0x79, 0x70, 0x74, 0x69, 0x6f, 0x6e, 0x2e, 0x6f,
	0x72, 0x67, 0x2f, 0x76, 0x31,
}

// agePQPrefix marks a post-quantum (ML-KEM-768 + X25519 hybrid) secret key.
const agePQPrefix = "AGE-SECRET-KEY-PQ-1"

// ageKey is a parsed secret key and the recipient it decrypts for.
type ageKey struct {
	id   age.Identity
	rcpt age.Recipient
}

type ageVault struct {
	key *ageKey
}

// parseAgeKey parses an X25519 or post-quantum hybrid age secret key.
func parseAgeKey(s string) (*ageKey, error) {
	if strings.HasPrefix(strings.ToUpper(s), agePQPrefix) {
		id, err := age.ParseHybridIdentity(s)
		if err != nil {
			return nil, err
		}
		return &ageKey{id: id, rcpt: id.Recipient()}, nil
	}
	id, err := age.ParseX25519Identity(s)
	if err != nil {
		return nil, err
	}
	return &ageKey{id: id, rcpt: id.Recipient()}, nil
}

func newAgeKey() string {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		log.Fatal(err)
	}
	return id.String()
}

func (v *ageVault) Encrypt(in io.Reader, out io.Writer) error {
	key, err := v.getKey()
	if err != nil {
		return err
	}
	encryptor, err := age.Encrypt(out, key.rcpt)
	if err != nil {
		return fmt.Errorf("encryptor err %w", err)
	}
	defer encryptor.Close() //nolint:errcheck
	_, err = io.Copy(encryptor, in)
	if err != nil {
		return fmt.Errorf("cannot copy to encryptor: %w", err)
	}

	err = encryptor.Close()
	if err != nil {
		return fmt.Errorf("cannot close encryptor %w", err)
	}
	return nil
}

func (v *ageVault) Decrypt(in io.Reader) (io.Reader, error) {
	key, err := v.getKey()
	if err != nil {
		return nil, err
	}
	return age.Decrypt(in, key.id)
}

func (v *ageVault) Magic() []byte {
	return headerAge
}

func (v *ageVault) loadKey(key string) error {
	k, err := parseAgeKey(key)
	if err != nil {
		return err
	}
	v.key = k
	return nil
}

func (v *ageVault) getKey() (_ *ageKey, err error) {
	if v.key != nil {
		return v.key, nil
	}
	keyStr := os.Getenv(ageEnv)
	if keyStr == "" {
		if sp := fsutil.FindAncestorPath(ageEnvScript); sp != "" {
			log.Debug("Getting vault key from", sp)
			keyStr, err = readFromScript(sp)
			if err != nil {
				log.Fatal(err)
			}
		}
	}
	if keyStr != "" {
		v.key, err = parseAgeKey(keyStr)
		if err != nil {
			return nil, err
		}
		return v.key, nil
	}

	return nil, fmt.Errorf("no $%s set, here's a new one: %s\n(or create .whip/secret.sh to generate it dynamically)", ageEnv, newAgeKey())
}

func (v *ageVault) Ready() bool {
	_, err := v.getKey()
	return err == nil
}

func (v *ageVault) genkey() string {
	return newAgeKey()
}

func readFromScript(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("failed to stat script %s: %v", path, err)
	}

	if fi.IsDir() {
		return "", fmt.Errorf("script %s is a directory", path)
	}

	if fi.Mode()&0o100 == 0 {
		return "", fmt.Errorf("script %s is not executable", path)
	}

	data, err := exec.Command(path).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("failed to execute script %s: %v\n%s", path, err, string(data))
	}

	return string(bytes.TrimSpace(data)), nil
}
