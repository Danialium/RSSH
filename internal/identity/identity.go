package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Config holds both the persistent cryptographic node identity and user transport preferences.
type Config struct {
	PrivateKeyHex string   `json:"private_key_hex"`
	PublicKeyHex  string   `json:"public_key_hex"`
	DeviceID      string   `json:"device_id"`
	Alias         string   `json:"alias,omitempty"`
	AccessToken   string   `json:"access_token"`
	NetKey        string   `json:"net_key"`
	CloudflareURL string   `json:"cloudflare_url,omitempty"`
	CloudflareTok string   `json:"cloudflare_token,omitempty"`
	MQTTBrokers   []string `json:"mqtt_brokers,omitempty"`
	NostrRelays   []string `json:"nostr_relays,omitempty"`
	LANPort       int      `json:"lan_port,omitempty"`
}

// Store manages reading/writing Config, authorized_keys, and TOFU known_devices.
type Store struct {
	Dir    string
	Config Config

	PrivKey ed25519.PrivateKey
	PubKey  ed25519.PublicKey

	mu           sync.Mutex
	knownDevices map[string]string // normalizedDeviceID -> publicKeyHex
}

// DefaultNetKey is the built-in shared network key used by fresh installations.
// It is public and only provides zero-config grouping; users who need real
// network isolation or want to use --no-auth must set their own secret --net-key.
const DefaultNetKey = "rssh-default-global-net-v1"

var DefaultMQTTBrokers = []string{
	"wss://broker.hivemq.com:8884/mqtt",
}

var DefaultNostrRelays = []string{
	"wss://nos.lol",
	"wss://relay.primal.net",
}

// DefaultDir returns ~/.rssh
func DefaultDir() (string, error) {
	if env := os.Getenv("RSSH_HOME"); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".rssh"), nil
}

// LoadOrInit loads existing identity & config from dir, or generates a fresh Ed25519 identity.
func LoadOrInit(dir string) (*Store, error) {
	if dir == "" {
		var err error
		dir, err = DefaultDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	cfgPath := filepath.Join(dir, "config.json")
	var cfg Config
	data, err := os.ReadFile(cfgPath)
	if err == nil {
		if jErr := json.Unmarshal(data, &cfg); jErr != nil {
			return nil, fmt.Errorf("invalid config.json: %w", jErr)
		}
	}

	var pub ed25519.PublicKey
	var priv ed25519.PrivateKey

	if cfg.PrivateKeyHex != "" {
		rawPriv, dErr := hex.DecodeString(cfg.PrivateKeyHex)
		if dErr != nil || len(rawPriv) != ed25519.PrivateKeySize {
			return nil, errors.New("corrupted private_key_hex in config.json")
		}
		priv = ed25519.PrivateKey(rawPriv)
		pub = priv.Public().(ed25519.PublicKey)
	} else {
		var gErr error
		pub, priv, gErr = ed25519.GenerateKey(rand.Reader)
		if gErr != nil {
			return nil, gErr
		}
		cfg.PrivateKeyHex = hex.EncodeToString(priv)
	}

	cfg.PublicKeyHex = hex.EncodeToString(pub)
	cfg.DeviceID = DeriveDeviceID(pub)
	if cfg.AccessToken == "" {
		cfg.AccessToken = generateAccessToken()
	}
	if cfg.NetKey == "" {
		cfg.NetKey = DefaultNetKey
	}
	if len(cfg.MQTTBrokers) == 0 {
		cfg.MQTTBrokers = append([]string(nil), DefaultMQTTBrokers...)
	}
	if len(cfg.NostrRelays) == 0 {
		cfg.NostrRelays = append([]string(nil), DefaultNostrRelays...)
	}

	st := &Store{
		Dir:          dir,
		Config:       cfg,
		PrivKey:      priv,
		PubKey:       pub,
		knownDevices: make(map[string]string),
	}
	_ = st.loadKnownDevices()
	if err := st.Save(); err != nil {
		return nil, err
	}
	return st, nil
}

func (s *Store) Save() error {
	cfgPath := filepath.Join(s.Dir, "config.json")
	b, err := json.MarshalIndent(s.Config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cfgPath, b, 0600)
}

func (s *Store) AuthorizedKeysPath() string {
	return filepath.Join(s.Dir, "authorized_keys")
}

// DeriveDeviceID deterministically maps an Ed25519 public key to a 9-digit numeric ID (100000000..999999999).
func DeriveDeviceID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	v := binary.BigEndian.Uint64(h[:8])
	num := (v % 900_000_000) + 100_000_000
	return fmt.Sprintf("%09d", num)
}

// FormatID turns "482910334" into "482-910-334" for AnyDesk-style readability.
func FormatID(id string) string {
	n := NormalizeID(id)
	if len(n) == 9 && isAllDigits(n) {
		return n[0:3] + "-" + n[3:6] + "-" + n[6:9]
	}
	return n
}

// NormalizeID strips ".rssh" domain suffixes, hyphens, spaces, and lowercases aliases.
func NormalizeID(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	s = strings.TrimSuffix(s, ".rssh")
	digitsOnly := strings.ReplaceAll(s, "-", "")
	digitsOnly = strings.ReplaceAll(digitsOnly, " ", "")
	if len(digitsOnly) == 9 && isAllDigits(digitsOnly) {
		return digitsOnly
	}
	return s
}

func IsNumericID(normID string) bool {
	return len(normID) == 9 && isAllDigits(normID)
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func FingerprintShort(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

func generateAccessToken() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 9)
	for i := 0; i < 4; i++ {
		out[i] = alphabet[int(b[i])%len(alphabet)]
	}
	out[4] = '-'
	for i := 4; i < 8; i++ {
		out[i+1] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(out)
}

func (s *Store) knownDevicesPath() string {
	return filepath.Join(s.Dir, "known_devices.json")
}

func (s *Store) loadKnownDevices() error {
	b, err := os.ReadFile(s.knownDevicesPath())
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &s.knownDevices)
}

// KnownDevices returns a copy of pinned device IDs and their Ed25519 public keys.
func (s *Store) KnownDevices() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.knownDevices))
	for k, v := range s.knownDevices {
		out[k] = v
	}
	return out
}

// ForgetKnownDevice removes a pinned device key (TOFU reset).
func (s *Store) ForgetKnownDevice(id string) error {
	norm := NormalizeID(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.knownDevices, norm)
	b, err := json.MarshalIndent(s.knownDevices, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.knownDevicesPath(), b, 0600)
}

// VerifyOrPinDevice enforces Trust-On-First-Use (TOFU) public-key pinning for target device IDs.
func (s *Store) VerifyOrPinDevice(targetID string, remotePub ed25519.PublicKey, trustNew bool) error {
	norm := NormalizeID(targetID)
	if IsNumericID(norm) {
		derived := DeriveDeviceID(remotePub)
		if derived != norm {
			return fmt.Errorf("cryptographic ID mismatch: remote public key derives ID %s, expected %s", derived, norm)
		}
	}

	remoteHex := hex.EncodeToString(remotePub)
	s.mu.Lock()
	defer s.mu.Unlock()

	if pinned, ok := s.knownDevices[norm]; ok {
		if pinned != remoteHex {
			return fmt.Errorf("SECURITY ALERT: pinned Ed25519 key for device %s changed (pinned=%s.., got=%s..); remove from %s if intentional",
				FormatID(norm), pinned[:12], remoteHex[:12], s.knownDevicesPath())
		}
		return nil
	}

	if !trustNew {
		return fmt.Errorf("unknown device %s (key=%s) and TOFU disabled", FormatID(norm), remoteHex[:16])
	}

	s.knownDevices[norm] = remoteHex
	b, err := json.MarshalIndent(s.knownDevices, "", "  ")
	if err == nil {
		_ = os.WriteFile(s.knownDevicesPath(), b, 0600)
	}
	return nil
}
