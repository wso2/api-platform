/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package webhook

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// fakePortalSecrets holds the retained portal secrets per organization UUID and resolves them the
// way the service does: by hash alone, in whichever organization holds it.
type fakePortalSecrets map[string][]string

func (f fakePortalSecrets) PortalSecretOwner(_ context.Context, hash string) (string, string, error) {
	secret, owner := "", ""
	for orgID, secrets := range f {
		for _, s := range secrets {
			if SecretHash(s) != hash {
				continue
			}
			if owner != "" {
				return "", "", model.ErrWebhookSecretHashAmbiguous
			}
			secret, owner = s, orgID
		}
	}
	return secret, owner, nil
}

func (f fakePortalSecrets) PortalSecrets(_ context.Context, orgID string) ([]string, error) {
	return f[orgID], nil
}

func newPortalSecretReceiver(t *testing.T) (*Receiver, config.Webhook) {
	t.Helper()
	cfg := config.Webhook{
		Enabled: true, Secret: "global-secret", SignatureTolerance: 5 * time.Minute,
		MaxBodySize: 1 << 20, SignatureHeader: "X-Api-Portal-Signature", LegacySharedSecret: true,
	}
	orgs := fakeOrgResolver{"org-a": &model.Organization{ID: readOnlyTestOrgA, Handle: "org-a"}}
	r, err := NewReceiver(cfg, nil, nil, nil, nil, nil, orgs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewReceiver: %v", err)
	}
	r.SetPortalSecrets(fakePortalSecrets{
		readOnlyTestOrgA: {"whsec_newest", "whsec_older"},
		readOnlyTestOrgB: {"whsec_other_org"},
	})
	return r, cfg
}

// deliver posts an org-a event signed with signWith. secretHash is the value the portal puts in
// the envelope ("" omits it). The event type has no handler, so a request that authenticates ends
// in a validation error while one that does not ends in Unauthorized.
func deliver(t *testing.T, r *Receiver, cfg config.Webhook, signWith, secretHash string) error {
	t.Helper()
	signature, body := signedDelivery(signWith, secretHash)
	req := httptest.NewRequest(http.MethodPost, RoutePath, bytes.NewReader(body))
	req.Header.Set(cfg.SignatureHeader, signature)
	return r.ReceiveEvent(httptest.NewRecorder(), req)
}

// signedDelivery returns the signature header value and body of the org-a event deliver posts.
func signedDelivery(signWith, secretHash string) (string, []byte) {
	hashField := ""
	if secretHash != "" {
		hashField = `"secret_hash":"` + secretHash + `",`
	}
	body := []byte(`{"event_id":"evt-1","event_type":"portal.secret.test",` + hashField + `"org":{"ref_id":"org-a"},"data":{}}`)
	return sign(signWith, time.Now().Unix(), body), body
}

func errorCode(err error) string {
	var appErr *apperror.Error
	if errors.As(err, &appErr) {
		return appErr.Code
	}
	return ""
}

func authenticated(err error) bool { return errorCode(err) != apperror.CodeCommonUnauthorized }

func TestReceiver_SelectsTheSecretNamedByOrgAndSecretHash(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)

	for name, secret := range map[string]string{
		"newest portal version": "whsec_newest",
		"older portal version":  "whsec_older",
		"global secret":         "global-secret",
	} {
		if err := deliver(t, r, cfg, secret, SecretHash(secret)); !authenticated(err) {
			t.Errorf("%s: must authenticate, got %v", name, err)
		}
	}
}

func TestReceiver_RejectsADeliveryWhoseSecretHashNamesNoHeldSecret(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)

	cases := map[string]struct{ signWith, hash string }{
		"unknown secret":                   {"whsec_deleted", SecretHash("whsec_deleted")},
		"hash of a held secret, wrong key": {"whsec_forged", SecretHash("whsec_newest")},
		"garbage hash":                     {"whsec_newest", "not-a-hash"},
		// The hash names the older version but the signature is by the newer one: the named
		// secret is the only one checked, so another valid secret cannot stand in for it.
		"signed by a different held secret": {"whsec_newest", SecretHash("whsec_older")},
		"global secret key, other hash":     {"global-secret", SecretHash("whsec_older")},
	}
	for name, c := range cases {
		if err := deliver(t, r, cfg, c.signWith, c.hash); authenticated(err) {
			t.Errorf("%s: must be unauthorized, got %v", name, err)
		}
	}
}

func TestReceiver_WithoutSecretHashFallsBackToTheOrgsSecretsThenGlobal(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)

	for name, secret := range map[string]string{
		"portal secret": "whsec_older",
		"global secret": "global-secret",
	} {
		if err := deliver(t, r, cfg, secret, ""); !authenticated(err) {
			t.Errorf("%s without a hash must still authenticate, got %v", name, err)
		}
	}
	if err := deliver(t, r, cfg, "whsec_other_org", ""); authenticated(err) {
		t.Error("another org's secret must not authenticate without a hash either")
	}
}

func TestReceiver_WithoutSecretHashIsRejectedWhenLegacyIsDisabled(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)
	r.cfg.LegacySharedSecret = false

	for name, secret := range map[string]string{"portal secret": "whsec_older", "global secret": "global-secret"} {
		if got := errorCode(deliver(t, r, cfg, secret, "")); got != apperror.CodeCommonUnauthorized {
			t.Errorf("%s without a hash must be rejected when legacy is off, got %q", name, got)
		}
	}
	if err := deliver(t, r, cfg, "whsec_older", SecretHash("whsec_older")); !authenticated(err) {
		t.Errorf("a delivery with secret_hash is unaffected by the setting, got %v", err)
	}
}

func TestReceiver_DecryptorFollowsTheSecretThatVerified(t *testing.T) {
	r, _ := newPortalSecretReceiver(t)

	body := []byte(`{"event_id":"e","event_type":"x","secret_hash":"` + SecretHash("whsec_older") + `","org":{"ref_id":"org-a"},"data":{}}`)
	header := sign("whsec_older", time.Now().Unix(), body)
	d, _, err := r.authenticate(context.Background(), header, body)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	want, _ := NewDecryptor("whsec_older")
	if d == nil || !bytes.Equal(d.key, want.key) {
		t.Fatal("decryptor must be derived from the secret the hash selected")
	}
}

// failingPortalSecrets answers every lookup with a store error.
type failingPortalSecrets struct{ fakePortalSecrets }

func (failingPortalSecrets) PortalSecretOwner(context.Context, string) (string, string, error) {
	return "", "", errors.New("connection refused")
}

// A store outage is the platform's failure, not the portal's, so it is classified (and logged) as
// a server error rather than a bad signature. The route still answers it like every other failed
// delivery (TestReceiver_EveryFailedDeliveryGetsTheSameResponse).
func TestReceiver_ASecretLookupFailureIsAServerErrorNotAnAuthenticationFailure(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)
	r.SetPortalSecrets(failingPortalSecrets{})

	err := deliver(t, r, cfg, "whsec_newest", SecretHash("whsec_newest"))
	if got := errorCode(err); got != apperror.CodeCommonInternalError {
		t.Fatalf("lookup failure: want %s, got %q (%v)", apperror.CodeCommonInternalError, got, err)
	}
	// The shared secret never needs the store, so it still authenticates during an outage.
	if err := deliver(t, r, cfg, "global-secret", SecretHash("global-secret")); !authenticated(err) {
		t.Fatalf("global secret must still authenticate: %v", err)
	}
	// An unknown hash is still just an invalid signature.
	r.SetPortalSecrets(fakePortalSecrets{})
	if got := errorCode(deliver(t, r, cfg, "whsec_x", SecretHash("whsec_x"))); got != apperror.CodeCommonUnauthorized {
		t.Fatalf("unknown hash: want %s, got %q", apperror.CodeCommonUnauthorized, got)
	}
}

// Without a secret_hash every retained portal secret is a candidate; the count is bounded so one
// unauthenticated request cannot cost an HMAC per secret of a large organization.
func TestReceiver_BoundsTheSecretsTriedForADeliveryWithoutASecretHash(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)
	many := make([]string, 0, maxPortalSecretCandidates+5)
	for i := 0; i < maxPortalSecretCandidates+5; i++ {
		many = append(many, "whsec_filler_"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	many = append(many, "whsec_beyond_the_bound")
	r.SetPortalSecrets(fakePortalSecrets{readOnlyTestOrgA: many})

	if got := errorCode(deliver(t, r, cfg, "whsec_beyond_the_bound", "")); got != apperror.CodeCommonUnauthorized {
		t.Fatalf("a secret past the candidate bound must not authenticate, got %q", got)
	}
	if !authenticated(deliver(t, r, cfg, many[0], "")) {
		t.Fatal("a secret within the bound must authenticate")
	}
}

type failingOrgResolver struct{}

func (failingOrgResolver) GetOrganizationByHandle(string) (*model.Organization, error) {
	return nil, errors.New("db down")
}

// The organization of a delivery signed with a stored secret comes from the secret, so an outage of
// the organization lookup only affects deliveries whose organization is named by org.ref_id: those
// signed with the shared secret.
func TestReceiver_AnOrganizationLookupFailureIsAServerErrorNotAnAuthenticationFailure(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)
	r.orgs = failingOrgResolver{}

	if err := deliver(t, r, cfg, "whsec_newest", SecretHash("whsec_newest")); !authenticated(err) ||
		errorCode(err) == apperror.CodeCommonInternalError {
		t.Errorf("a stored secret needs no org lookup, got %q (%v)", errorCode(err), err)
	}
	if got := errorCode(deliver(t, r, cfg, "whsec_x", SecretHash("whsec_x"))); got != apperror.CodeCommonUnauthorized {
		t.Errorf("an unknown secret is still unauthorized, got %q", got)
	}
	// The shared secret authenticates without the lookup, and then needs it for the organization.
	signature, body := signedDelivery("global-secret", SecretHash("global-secret"))
	if _, _, err := r.authenticate(context.Background(), signature, body); err != nil {
		t.Errorf("global secret must authenticate without the org lookup: %v", err)
	}
	if got := errorCode(deliver(t, r, cfg, "global-secret", SecretHash("global-secret"))); got != apperror.CodeCommonInternalError {
		t.Errorf("an org lookup outage for a shared-secret delivery must be %s, got %q", apperror.CodeCommonInternalError, got)
	}
}

// orgOfDelivery posts body signed with signWith and returns the organization the event was handled
// for, or the delivery's error when it was not handled.
func orgOfDelivery(t *testing.T, r *Receiver, cfg config.Webhook, signWith string, body []byte) (string, error) {
	t.Helper()
	handledFor := ""
	r.handlers["portal.secret.test"] = func(_ context.Context, env *Envelope) error {
		handledFor = env.OrgID
		return nil
	}
	req := httptest.NewRequest(http.MethodPost, RoutePath, bytes.NewReader(body))
	req.Header.Set(cfg.SignatureHeader, sign(signWith, time.Now().Unix(), body))
	err := r.ReceiveEvent(httptest.NewRecorder(), req)
	return handledFor, err
}

func eventBody(secretHash, org string) []byte {
	return []byte(`{"event_id":"evt-1","event_type":"portal.secret.test","secret_hash":"` + secretHash + `",` + org + `"data":{}}`)
}

// A stored secret names its organization: the delivery is for the organization that owns the
// secret, whatever org.ref_id says, and org.ref_id may be left out.
func TestReceiver_AStoredSecretGivesTheDeliveryItsOrganization(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)

	for name, org := range map[string]string{
		"ref_id names the owner":   `"org":{"ref_id":"org-b"},`,
		"ref_id names another org": `"org":{"ref_id":"org-a"},`,
		"ref_id unknown":           `"org":{"ref_id":"no-such-org"},`,
		"no org":                   ``,
	} {
		got, err := orgOfDelivery(t, r, cfg, "whsec_other_org", eventBody(SecretHash("whsec_other_org"), org))
		if err != nil || got != readOnlyTestOrgB {
			t.Errorf("%s: want the secret's organization %s, got %q (%v)", name, readOnlyTestOrgB, got, err)
		}
	}
	got, err := orgOfDelivery(t, r, cfg, "whsec_older", eventBody(SecretHash("whsec_older"), ``))
	if err != nil || got != readOnlyTestOrgA {
		t.Errorf("org-a's secret: want %s, got %q (%v)", readOnlyTestOrgA, got, err)
	}
}

// The shared secret belongs to no organization, so a delivery signed with it is for the
// organization org.ref_id names, which it must name.
func TestReceiver_TheSharedSecretTakesTheOrganizationFromRefID(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)

	got, err := orgOfDelivery(t, r, cfg, "global-secret", eventBody(SecretHash("global-secret"), `"org":{"ref_id":"org-a"},`))
	if err != nil || got != readOnlyTestOrgA {
		t.Fatalf("shared secret: want the org ref_id names (%s), got %q (%v)", readOnlyTestOrgA, got, err)
	}
	if got, err := orgOfDelivery(t, r, cfg, "global-secret", eventBody(SecretHash("global-secret"), ``)); got != "" ||
		errorCode(err) != apperror.CodeCommonValidationFailed {
		t.Fatalf("shared secret without org.ref_id: want a validation failure, got %q (%v)", got, err)
	}
	if got, err := orgOfDelivery(t, r, cfg, "global-secret", eventBody(SecretHash("global-secret"), `"org":{"ref_id":"no-such-org"},`)); got != "" || err == nil {
		t.Fatalf("shared secret naming an unknown org must not be handled, got %q (%v)", got, err)
	}
}

// A hash two stored secrets share names neither: the delivery is refused rather than given to one
// of the organizations.
func TestReceiver_RefusesAHashMoreThanOneStoredSecretHas(t *testing.T) {
	r, cfg := newPortalSecretReceiver(t)
	r.SetPortalSecrets(fakePortalSecrets{readOnlyTestOrgA: {"whsec_shared"}, readOnlyTestOrgB: {"whsec_shared"}})

	if got := errorCode(deliver(t, r, cfg, "whsec_shared", SecretHash("whsec_shared"))); got != apperror.CodeCommonUnauthorized {
		t.Fatalf("an ambiguous hash must be unauthorized, got %q", got)
	}
}
