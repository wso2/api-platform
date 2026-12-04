package gatewayclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDeleteResourceKeepsTheRefusalBody covers a delete the gateway refuses: the
// error keeps the gateway's body, so the operator can say which APIs block it.
func TestDeleteResourceKeepsTheRefusalBody(t *testing.T) {
	const refusal = `{"status":"error","message":"client-CA authority 'partner-b' is named by a deployed API; remove those references first",` +
		`"errors":[{"field":"spec.policies[0].params.accept[0].ca","message":"referenced by API 'multi'"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(refusal))
	}))
	t.Cleanup(srv.Close)

	err := DeleteResource(context.Background(), srv.URL, ManagementAPIBasePath+"/certificates", "cert-id", nil)
	var refused *NonRetryableError
	require.True(t, errors.As(err, &refused))
	require.Equal(t, http.StatusConflict, refused.StatusCode)
	require.JSONEq(t, refusal, string(refused.Body))
}
