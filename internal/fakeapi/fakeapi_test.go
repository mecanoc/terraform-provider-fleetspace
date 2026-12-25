package fakeapi

import (
	"net/http"
	"strings"
	"testing"
)

// The provider tests are worth something only if a breach of the contract is seen.
func TestContractIsEnforced(t *testing.T) {
	a := New()
	defer a.Close()
	for _, body := range []string{
		`{"name":"x","format":"qcow2","size_bytes":1,"sha256":"` + strings.Repeat("a", 64) + `","unknown":1}`,
		`{"name":"y","format":"vmdk","size_bytes":1,"sha256":"` + strings.Repeat("a", 64) + `"}`,
	} {
		a.Contract = nil
		req, _ := http.NewRequest(http.MethodPost, a.Endpoint()+"/"+Space+"/images", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if len(a.Contract) == 0 {
			t.Errorf("accepted: %s", body)
		}
	}
}
