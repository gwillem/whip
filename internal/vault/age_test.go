package vault

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const ageTestKey = "AGE-SECRET-KEY-1ATU93PUH73GSD6UXHVU4GYQ2JKM5SJ0SNUH8UWPGCQ0HWYUEL5WQRVYT4V"

var ageTestVault = &ageVault{}

func init() {
	_ = ageTestVault.loadKey(ageTestKey)
}

func Test_OpenRegular(t *testing.T) {
	fh, err := Open("testdata/plaintext")
	require.NoError(t, err)
	data, err := io.ReadAll(fh)
	require.NoError(t, err)
	require.Equal(t, "boe\n", string(data))
	_ = fh.Close()
}

func Test_OpenAge(t *testing.T) {
	require.NoError(t, ageTestVault.loadKey(ageTestKey))
	oldAll := allVaulters
	defer func() {
		allVaulters = oldAll
	}()
	allVaulters = []Vaulter{ageTestVault}
	fh, err := Open("testdata/sample.age")
	require.NoError(t, err)
	data, err := io.ReadAll(fh)
	require.NoError(t, err)
	require.Equal(t, "hoi\n", string(data))
	_ = fh.Close()
}

func Test_OpenNonExistingFile(t *testing.T) {
	fh, err := Open("/doesnotexist_92387892348")
	require.Error(t, err)
	require.True(t, os.IsNotExist(err))
	if fh != nil {
		_ = fh.Close()
	}
}

func Test_OpenEmptyFile(t *testing.T) {
	tmp, err := os.CreateTemp("", "dlsfsd")
	require.NoError(t, err)
	_ = tmp.Close()
	defer os.Remove(tmp.Name()) //nolint:errcheck

	fh, err := Open(tmp.Name())
	require.NoError(t, err)
	data, err := io.ReadAll(fh)
	require.NoError(t, err)
	require.Empty(t, data)
	_ = fh.Close()
}

func Test_readFromScript(t *testing.T) {
	got, err := readFromScript("bogus script")
	require.Empty(t, got)
	require.Error(t, err)
	require.Contains(t, err.Error(), "bogus script")
}

func Test_readFromScript_nonZeroExit(t *testing.T) {
	// Create a temporary script that fails with an error message
	script, err := os.CreateTemp("", "test-secret-*.sh")
	require.NoError(t, err)
	defer os.Remove(script.Name()) //nolint:errcheck

	_, err = script.WriteString("#!/bin/sh\necho 'custom error message' >&2\nexit 1\n")
	require.NoError(t, err)
	_ = script.Close()

	require.NoError(t, os.Chmod(script.Name(), 0o755))

	got, err := readFromScript(script.Name())
	require.Empty(t, got)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exit status 1")
	require.Contains(t, err.Error(), "custom error message")
}

func TestAgeRoundTripKeyTypes(t *testing.T) {
	pq, err := (&ageVault{}).genkey()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(pq, "AGE-SECRET-KEY-PQ-1"), "new keys must be post-quantum: %s", pq)

	for name, key := range map[string]string{"x25519": ageTestKey, "pq": pq} {
		t.Run(name, func(t *testing.T) {
			v := &ageVault{}
			require.NoError(t, v.loadKey(key))
			var ct bytes.Buffer
			require.NoError(t, v.Encrypt(strings.NewReader("secret"), &ct))
			r, err := v.Decrypt(&ct)
			require.NoError(t, err)
			pt, err := io.ReadAll(r)
			require.NoError(t, err)
			require.Equal(t, "secret", string(pt))
		})
	}
}

func TestAgeLoadKeyInvalid(t *testing.T) {
	require.Error(t, (&ageVault{}).loadKey("AGE-SECRET-KEY-PQ-1BOGUS"))
	require.Error(t, (&ageVault{}).loadKey("garbage"))
}

func TestAgeKeyPQFlag(t *testing.T) {
	k, err := parseAgeKey(ageTestKey)
	require.NoError(t, err)
	require.False(t, k.pq)
	pq, err := (&ageVault{}).genkey()
	require.NoError(t, err)
	k, err = parseAgeKey(pq)
	require.NoError(t, err)
	require.True(t, k.pq)
}

func TestNoVaulterErr(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("WHIP_KEY", "")
	require.ErrorContains(t, noVaulterErr(), "AGE-SECRET-KEY-PQ-1")

	t.Setenv("WHIP_KEY", ageTestKey+"X")
	err := noVaulterErr()
	require.ErrorContains(t, err, "invalid key in $WHIP_KEY")
	require.NotContains(t, err.Error(), "AGE-SECRET-KEY-PQ-1")
}

func TestInvalidAgeKeyNoAnsibleFallback(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("WHIP_KEY", ageTestKey+"X")
	t.Setenv("ANSIBLE_VAULT_PASSWORD", "secret")
	var out bytes.Buffer
	require.ErrorContains(t, EncryptStream(strings.NewReader("x"), &out), "invalid key in $WHIP_KEY")
	require.Zero(t, out.Len())
	require.ErrorContains(t, LaunchEditor(t.TempDir()+"/f"), "invalid key in $WHIP_KEY")
}

// withSecretScript chdirs to a temp dir holding an executable .whip/secret.sh
// with the given body, unsets WHIP_KEY and clears the shared vault's cached key.
func withSecretScript(t *testing.T, body string) string {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("WHIP_KEY", "")
	require.NoError(t, os.MkdirAll(dir+"/.whip", 0o755))
	require.NoError(t, os.WriteFile(dir+"/"+ageEnvScript, []byte("#!/bin/sh\n"+body), 0o755))
	defaultAge.key = nil
	t.Cleanup(func() { defaultAge.key = nil })
	return dir
}

func TestSecretScriptRunsOnce(t *testing.T) {
	dir := withSecretScript(t, "echo x >> calls\necho "+ageTestKey+"\n")
	var out bytes.Buffer
	require.NoError(t, EncryptStream(strings.NewReader("x"), &out))
	calls, err := os.ReadFile(dir + "/calls")
	require.NoError(t, err)
	require.Equal(t, "x\n", string(calls))
}

func TestSecretScriptErrors(t *testing.T) {
	withSecretScript(t, "exit 3\n")
	require.ErrorContains(t, ageKeyErr(), ageEnvScript)

	withSecretScript(t, "echo bogus\n")
	err := ageKeyErr()
	require.ErrorContains(t, err, ageEnvScript)
	require.NotContains(t, err.Error(), "$WHIP_KEY")
}

func TestConvertInvalidKey(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("WHIP_KEY", ageTestKey+"X")
	t.Setenv("ANSIBLE_VAULT_PASSWORD", "secret")
	require.ErrorContains(t, ConvertAnsibleToWhip("."), "invalid key in $WHIP_KEY")
}

func TestDecryptNoKeyNamesSources(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("WHIP_KEY", "")
	defaultAge.key = nil
	_, err := (&ageVault{}).Decrypt(strings.NewReader("x"))
	require.ErrorContains(t, err, "WHIP_KEY")
	require.ErrorContains(t, err, ageEnvScript)
}
