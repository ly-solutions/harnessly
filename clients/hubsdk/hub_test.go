package hubsdk

import "testing"

func TestManagementCatalog(t *testing.T) {
	for _, path := range []string{"/api/me", "/api/orgs/test/teams", "/api/orgs/a/people?scope=team:x&period=week", "/api/v2/machines?machine=test"} {
		if err := (Call{Method: "GET", Path: path}).Validate(); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{"https://example.com/api/me", "/api/auth/device", "/api/orgs/..", "/api/orgs/%2f", "/api/orgs//teams", "/api/machines/vm/open", "/api/v2/machines", "/api/v2/machines?machine=a&machine=b", "/api/v2/machines?machine=x&stream=true", "/api/orgs/a/teams#abc", "/api/management/review"} {
		if (Call{Method: "GET", Path: path}).Validate() == nil {
			t.Error(path)
		}
	}
}
