package vault

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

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

// errNoAgeKey means neither $WHIP_KEY nor .whip/secret.sh supplied a key.
var errNoAgeKey = fmt.Errorf("no age key, set $%s or create %s", ageEnv, ageEnvScript)

// warnNonPQ warns once per process when a non post-quantum key is loaded.
var warnNonPQ sync.Once

// ageKey is a parsed secret key and the recipient it decrypts for.
type ageKey struct {
	id   age.Identity
	rcpt age.Recipient
	pq   bool
}

type ageVault struct {
	key *ageKey
}

// parseAgeKey parses an X25519 or post-quantum hybrid age secret key.
func parseAgeKey(s string) (*ageKey, error) {
	if strings.HasPrefix(s, agePQPrefix) {
		id, err := age.ParseHybridIdentity(s)
		if err != nil {
			return nil, err
		}
		return &ageKey{id: id, rcpt: id.Recipient(), pq: true}, nil
	}
	id, err := age.ParseX25519Identity(s)
	if err != nil {
		return nil, err
	}
	return &ageKey{id: id, rcpt: id.Recipient()}, nil
}

// ageKeyErr reports an age key that is set but cannot be loaded, so callers
// fail instead of falling back to another vaulter.
func ageKeyErr() error {
	if _, err := defaultAge.getKey(); err != nil && !errors.Is(err, errNoAgeKey) {
		return err
	}
	return nil
}

// noVaulterErr explains why no vaulter is ready: an invalid age key, or none
// at all, in which case it suggests a freshly generated one.
func noVaulterErr() error {
	if err := ageKeyErr(); err != nil {
		return err
	}
	key, err := (&ageVault{}).genkey()
	if err != nil {
		return err
	}
	return fmt.Errorf("no valid encryption method found, "+
		"set %s or ANSIBLE_VAULT_PASSWORD\n"+
		"for example, export %s=\"%s\"\n"+
		"(or create %s to generate it dynamically)", ageEnv, ageEnv, key, ageEnvScript)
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
	keyStr, source := os.Getenv(ageEnv), "$"+ageEnv
	if keyStr == "" {
		sp := fsutil.FindAncestorPath(ageEnvScript)
		if sp == "" {
			return nil, errNoAgeKey
		}
		log.Debug("Getting vault key from", sp)
		if keyStr, err = readFromScript(sp); err != nil {
			return nil, fmt.Errorf("cannot get key from %s: %w", ageEnvScript, err)
		}
		source = ageEnvScript
	}
	k, err := parseAgeKey(keyStr)
	if err != nil {
		return nil, fmt.Errorf("invalid key in %s: %w", source, err)
	}
	if !k.pq {
		warnNonPQ.Do(func() {
			fmt.Fprintln(os.Stderr, "warning: age key is X25519, which is not post-quantum. "+
				"Generate a PQ key with `age-keygen` (age >= 1.4) or `age-keygen -pq` (age 1.3), "+
				"re-encrypt your files and rotate the secrets in them. See https://age-encryption.org/pq-warning")
		})
	}
	v.key = k
	return k, nil
}

func (v *ageVault) Ready() bool {
	_, err := v.getKey()
	return err == nil
}

func (v *ageVault) genkey() (string, error) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", err
	}
	return id.String(), nil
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
