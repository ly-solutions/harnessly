package hubproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// The safe of a machine kept by its hub (docs/safe.md, "The hub's safe"): the runtime asks its machine agent, the agent
// signs the request with the machine's key and posts it to SecretsPath, and the hub reads or writes the owner's folder
// on its Vault-compatible server. A value comes back sealed to the machine's X25519 key, never in the clear.
const (
	// SecretsDomain is the first line of the message signed for a request to the hub's safe.
	SecretsDomain = "harnessly-agent-secrets-v1"
	// SecretsPath is where the hub answers it.
	SecretsPath = "/agent/secrets"
	// MaxSecretsBody bounds the request: the largest value of the safe (64 KiB) with room for its JSON.
	MaxSecretsBody = 160 << 10
	// maxSealedParts bounds the parts an answer is sealed in.
	maxSealedParts = 32
)

// The operations of the hub's safe.
const (
	SecretsList   = "list"
	SecretsRead   = "read"
	SecretsWrite  = "write"
	SecretsDelete = "delete"
	// SecretsRef reads a key an administrator keeps at a path of the server, when the hub lets machines read it.
	SecretsRef = "ref"
	// SecretsConn reads the key of a managed connection (Name is the connection): only the machine that holds its
	// binding now gets it. The data has "value" and, for a header, "header".
	SecretsConn = "conn"
	// SecretsWho asks whose machine this is, before the machine puts a list of its person there or takes one: the
	// answer has Person and Handed and nothing of the safe. A hub of before refuses it as an unknown operation.
	SecretsWho = "who"
	// SecretsLease takes the one lease of a secret that has to be changed by one machine at a time (the sign-in of a
	// service that spends its refresh token at each renewal), SecretsSwap writes the secret while Holder still has the
	// lease and gives it up, SecretsRelease gives it up without a write. They are operations of their own and not fields
	// of write: an agent of before drops a field it does not know, and a guarded write would go through as a plain one.
	SecretsLease   = "lease"
	SecretsSwap    = "swap"
	SecretsRelease = "release"
)

// What SecretsLease answers (SecretsAnswer.Lease).
const (
	// LeaseGranted: the asker holds it now.
	LeaseGranted = "granted"
	// LeaseBusy: another holder has it.
	LeaseBusy = "busy"
	// LeaseAbandoned: another holder had it, its time ran out and it was never given up: its machine died, or cannot
	// reach the hub, and may still come with the value. Only Force takes such a lease.
	LeaseAbandoned = "abandoned"
)

// SecretsRequest is one request to the hub's safe. Name is a secret of the machine's owner (read, write, delete); Path
// is a folder of the server (ref); Data is what write keeps.
type SecretsRequest struct {
	Op      string            `json:"op"`
	Name    string            `json:"name,omitempty"`
	Path    string            `json:"path,omitempty"`
	Data    map[string]string `json:"data,omitempty"`
	Binding *SecretBinding    `json:"binding,omitempty"`
	// Person is the tag (SecretsWho) of the person the machine asks for. When it is another's by now the hub refuses with
	// CodePersonChanged and does nothing. Without it the hub gives none of the person's lists by itself.
	Person string `json:"person,omitempty"`
	// Holder is who takes, uses or gives up a lease: a random word of the asker's, new for each renewal. Force takes it
	// from another holder. Lease, swap and release need Person as well.
	Holder string `json:"holder,omitempty"`
	Force  bool   `json:"force,omitempty"`
	// New asks a write to keep what the name has already: a name that is taken is refused (safe_exists). A hub of before
	// does not know it and writes, so the machine looks first all the same.
	New bool `json:"new,omitempty"`
}

// CodePersonChanged is the hub's refusal of a request for a person who is not the machine's owner any more.
const CodePersonChanged = "person_changed"

// SecretBinding pins a credential request to the holder epoch and configuration revision it will use.
// A hub that checks both echoes Binding in the sealed response; a missing echo is not an authorization.
type SecretBinding struct {
	Epoch   int64 `json:"epoch"`
	Version int64 `json:"version"`
}

// SecretsAnswer is the hub's answer: the names (list), the data that was read, as JSON sealed in parts (read, ref), or
// whose machine asks (who).
type SecretsAnswer struct {
	Names  []string   `json:"names,omitempty"`
	Sealed []Envelope `json:"sealed,omitempty"`
	// Person is the machine's owner as a stable tag that names nobody; Handed: somebody else had the machine before, and
	// Since is when it became this person's (Unix milliseconds, 0: not known). They answer SecretsWho only.
	Person string `json:"person,omitempty"`
	Handed bool   `json:"handed,omitempty"`
	Since  int64  `json:"since,omitempty"`
	// Leases, with who: this hub knows SecretsLease, SecretsSwap and SecretsRelease. Lease is what SecretsLease came to.
	Leases bool   `json:"leases,omitempty"`
	Lease  string `json:"lease,omitempty"`
}

// PersonTag is the tag of a person's id in SecretsAnswer.Person.
func PersonTag(userID string) string {
	sum := sha256.Sum256([]byte("harnessly-person-v1:" + userID))
	return hex.EncodeToString(sum[:16])
}

// secretsHost is the host line of the signed message with the digest of the body under it, so a signature is good for
// this request only, not for another one sent with the same header.
func secretsHost(host string, body []byte) string {
	sum := sha256.Sum256(body)
	return host + "\n" + hex.EncodeToString(sum[:])
}

// SignSecrets makes the Authorization header value of a request to the hub's safe with this body.
func SignSecrets(priv ed25519.PrivateKey, machineID string, now time.Time, host string, body []byte) (string, error) {
	return signHeader(SecretsDomain, priv, machineID, now, secretsHost(host, body))
}

// VerifySecrets is VerifyDial for the header SignSecrets made over body.
func VerifySecrets(pub ed25519.PublicKey, a DialAuth, host string, now time.Time, body []byte) error {
	return verifyHeader(SecretsDomain, pub, a, secretsHost(host, body), now)
}

func secretPurpose(nonce string, i, n int) string {
	return fmt.Sprintf("secret:%s:%d/%d", nonce, i, n)
}

// SealSecret seals plaintext to the machine's key in parts of at most MaxSealed, each bound to the nonce of the request
// it answers and to its place, so an answer cannot be replayed to another request nor its parts reordered.
func SealSecret(encPub []byte, machineID, nonce string, plaintext []byte) ([]Envelope, error) {
	n := (len(plaintext) + MaxSealed - 1) / MaxSealed
	if n == 0 {
		n = 1
	}
	if n > maxSealedParts {
		return nil, errors.New("too large to seal")
	}
	out := make([]Envelope, 0, n)
	for i := range n {
		part := plaintext[i*MaxSealed : min(len(plaintext), (i+1)*MaxSealed)]
		e, err := Seal(encPub, machineID, secretPurpose(nonce, i, n), part)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// OpenSecret opens what SealSecret sealed for the request with this nonce.
func OpenSecret(encPriv []byte, machineID, nonce string, parts []Envelope) ([]byte, error) {
	n := len(parts)
	if n == 0 || n > maxSealedParts {
		return nil, ErrEnvelope
	}
	var out []byte
	for i, e := range parts {
		p, err := Open(encPriv, machineID, secretPurpose(nonce, i, n), e)
		if err != nil {
			return nil, err
		}
		out = append(out, p...)
	}
	return out, nil
}
