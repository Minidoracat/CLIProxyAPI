package management

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
)

// The toggle must survive the shared credential field sync: PATCH, listing and
// reloading the persisted metadata all have to agree.
func TestPatchAuthFileFieldsEnable1MContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h, manager, record := newExcludedModelsPatchTestHandler(t, "oauth")
	for _, tt := range []struct {
		fields string
		want   bool
	}{
		{`"enable_1m_context":true`, true},
		{`"enable_1m_context":false`, false},
		{`"enable_1m_context":"true"`, true},
		{`"enable_1m_context":null`, false},
	} {
		if rec := patchExcludedModelsFields(h, tt.fields); rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d: %s", tt.fields, rec.Code, rec.Body.String())
		}
		patched, ok := manager.GetByID(record.ID)
		if !ok {
			t.Fatal("updated auth missing")
		}
		patched.Attributes["path"] = record.FileName // Listing skips credentials without a file.
		if got := patched.Attributes["enable_1m_context"] == "true"; got != tt.want {
			t.Errorf("%s: patched attributes = %v, want enabled %v", tt.fields, patched.Attributes, tt.want)
		}
		if _, listed := h.buildAuthFileEntry(patched, authFileQuotaContext{})["enable_1m_context"]; listed != tt.want {
			t.Errorf("%s: listed = %v, want %v", tt.fields, listed, tt.want)
		}

		reloaded := patched.Clone()
		reloaded.Attributes = nil
		if err := sdkAuth.ApplyOAuthFileMetadata(reloaded, reloaded.Metadata, false); err != nil {
			t.Fatal(err)
		}
		if got := reloaded.Attributes["enable_1m_context"] == "true"; got != tt.want {
			t.Errorf("%s: reloaded attributes = %v, want enabled %v", tt.fields, reloaded.Attributes, tt.want)
		}
	}
}
