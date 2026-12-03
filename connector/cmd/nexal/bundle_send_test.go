package main

import (
	"context"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nexal/connector/internal/bundletransfer"
	"nexal/connector/internal/client"
	"nexal/connector/internal/config"
)

// writeDonorBundle creates a valid private four-file donor client folder.
func writeDonorBundle(t *testing.T) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := x509.MarshalPKCS8PrivateKey(priv)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	conn, _ := json.Marshal(map[string]any{"schemaVersion": 1, "pages": 64,
		"endpoint": "192.168.1.20:9443", "caSHA256": bundletransfer.Fingerprint(caPEM),
		"expiresAt": now.Add(30 * time.Minute).UTC()})
	dir := filepath.Join(t.TempDir(), "bundle")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"ca.pem":          caPEM,
		"cert.pem":        pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"key.pem":         pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}),
		"connection.json": conn,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func bundleSendFixture(t *testing.T, putStatus int) (args func(fingerprint string) []string, key *mlkem.DecapsulationKey768, puts *[]string, transfer client.Transfer) {
	t.Helper()
	donor := "22222222-2222-4222-8222-222222222222"
	var err error
	key, err = mlkem.GenerateKey768()
	if err != nil {
		t.Fatal(err)
	}
	transfer = client.Transfer{
		ID: bundleTestID, DonorHostID: donor, ReceiverHostID: "33333333-3333-4333-8333-333333333333",
		PublicKey: base64.StdEncoding.EncodeToString(key.EncapsulationKey().Bytes()),
		ExpiresAt: time.Now().Add(5 * time.Minute).UTC().Format(time.RFC3339Nano), State: "pending",
	}
	got := []string{}
	puts = &got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			var in struct {
				Ciphertext string `json:"ciphertext"`
			}
			_ = json.Unmarshal(body, &in)
			got = append(got, in.Ciphertext)
			w.WriteHeader(putStatus)
			_, _ = w.Write([]byte(`{"accepted":true}`))
			return
		}
		_ = json.NewEncoder(w).Encode(transfer)
	}))
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "private", "config.json")
	c := config.Config{
		Version: 1, Coordinator: srv.URL, Name: "M2 mini", Listen: "127.0.0.1:8788",
		Development: true, DevSecrets: true, Paused: true, MemoryLimitBytes: 256 << 20,
		ReserveMemoryBytes: 4096 << 20, IdleSeconds: 300, HostID: donor,
	}
	if err := config.Save(path, c); err != nil {
		t.Fatal(err)
	}
	s, err := config.NewSecrets(path, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "host", strings.Repeat("h", 40)); err != nil {
		t.Fatal(err)
	}
	bundleDir := writeDonorBundle(t)
	args = func(fingerprint string) []string {
		return []string{"--transfer", bundleTestID, "--bundle", bundleDir, "--receiver-key-sha256", fingerprint, "--config", path}
	}
	return
}

func TestBundleSendUploadsCiphertextOnlyReceiverCanOpen(t *testing.T) {
	args, key, puts, transfer := bundleSendFixture(t, http.StatusOK)
	fp := bundletransfer.Fingerprint(key.EncapsulationKey().Bytes())
	if err := bundleCommand(context.Background(), "bundle-send", args(fp)); err != nil {
		t.Fatalf("valid send failed: %v", err)
	}
	if len(*puts) != 1 {
		t.Fatalf("want exactly one upload, got %d", len(*puts))
	}
	if strings.Contains((*puts)[0], "PRIVATE KEY") {
		t.Fatal("upload must be ciphertext")
	}
	transfer.Ciphertext = &(*puts)[0]
	opened, err := bundletransfer.Open(transfer, key)
	if err != nil {
		t.Fatalf("receiver cannot open uploaded bundle: %v", err)
	}
	if err := bundletransfer.Validate(opened); err != nil {
		t.Fatalf("opened bundle invalid: %v", err)
	}
}

func TestBundleSendRefusesWrongReceiverFingerprintWithoutUploading(t *testing.T) {
	args, _, puts, _ := bundleSendFixture(t, http.StatusOK)
	err := bundleCommand(context.Background(), "bundle-send", args(strings.Repeat("a", 64)))
	if err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("wrong fingerprint not refused: %v", err)
	}
	if len(*puts) != 0 {
		t.Fatal("nothing may be uploaded on fingerprint mismatch")
	}
}

func TestBundleSendWarnsWhenUploadNotAcknowledged(t *testing.T) {
	args, key, _, _ := bundleSendFixture(t, http.StatusInternalServerError)
	fp := bundletransfer.Fingerprint(key.EncapsulationKey().Bytes())
	err := bundleCommand(context.Background(), "bundle-send", args(fp))
	if err == nil || !strings.Contains(err.Error(), "do not blindly replace") {
		t.Fatalf("failed upload must warn against blind replacement: %v", err)
	}
}
