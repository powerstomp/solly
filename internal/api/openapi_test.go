package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

type nilSliceSearchStub struct {
	stubSearch
}

func (*nilSliceSearchStub) ListSearches(context.Context) []SearchSessionDTO { return nil }

func TestOpenAPISchemaInvariants(t *testing.T) {
	handler, _ := NewAPI()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /openapi.json status = %d", rec.Code)
	}

	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any `json:"properties"`
				Required   []string                  `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode openapi.json: %v", err)
	}

	for name, schema := range doc.Components.Schemas {
		for prop, def := range schema.Properties {
			if types, ok := def["type"].([]any); ok {
				if len(types) == 2 && types[0] == "array" && types[1] == "null" {
					t.Errorf("schema %s.%s allows null array; expected non-nullable array", name, prop)
				}
			}
		}
	}

	wish, ok := doc.Components.Schemas["WishlistDTO"]
	if !ok {
		t.Fatal("missing WishlistDTO schema")
	}
	if _, dead := wish.Properties["filter_json"]; dead {
		t.Errorf("dead field WishlistDTO.filter_json reappeared")
	}

	cfgView := doc.Components.Schemas["ConfigView"]
	for _, field := range []string{"allowed_origins", "auto_join_rooms", "shares", "share_filters"} {
		if !slices.Contains(cfgView.Required, field) {
			t.Errorf("ConfigView.%s should be required", field)
		}
	}

	for _, name := range []string{"TransferDTO", "TransferPayload", "StatusSnapshot", "ConnStatusPayload", "RuntimeDiagnosticsDTO"} {
		sc := doc.Components.Schemas[name]
		if name == "TransferDTO" || name == "TransferPayload" {
			if _, hasEnum := sc.Properties["direction"]["enum"]; !hasEnum {
				t.Errorf("%s.direction missing enum", name)
			}
		}
		if _, hasEnum := sc.Properties["state"]["enum"]; !hasEnum {
			t.Errorf("%s.state missing enum", name)
		}
	}
	clearItems, _ := doc.Components.Schemas["ClearTransfersInputBody"].Properties["states"]["items"].(map[string]any)
	if _, hasEnum := clearItems["enum"]; !hasEnum {
		t.Errorf("ClearTransfersInputBody.states items missing enum")
	}

	// Optional timestamps use time.Time + omitzero (not *time.Time).
	for schemaName, field := range map[string]string{
		"SharesSummary":           "last_scan_at",
		"RuntimeDiagnosticsDTO":   "next_wishlist_at",
		"SearchSessionDTO":        "last_hit_at",
		"WishlistDTO":             "last_hit_at",
		"ListWishlistsOutputBody": "next_run_at",
	} {
		sc := doc.Components.Schemas[schemaName]
		if slices.Contains(sc.Required, field) {
			t.Errorf("%s.%s should be optional (omitzero)", schemaName, field)
		}
	}

	// Regression guards for unified OpenAPI / SSE contracts.
	for _, removed := range []string{"PrivateMessagePayload", "HealthOutputBody", "Snapshot"} {
		if _, exists := doc.Components.Schemas[removed]; exists {
			t.Errorf("removed schema %s reappeared in OpenAPI", removed)
		}
	}
	for _, schemaName := range []string{"SearchGroupedResultsPage", "BrowseSearchDTO"} {
		if _, ok := doc.Components.Schemas[schemaName].Properties["items"]; !ok {
			t.Errorf("%s missing unified items field", schemaName)
		}
	}
	if _, ok := doc.Components.Schemas["RemoteFileDTO"].Properties["filename"]; !ok {
		t.Errorf("RemoteFileDTO missing unified filename field")
	}
	for schemaName, field := range map[string]string{
		"TransferPayload":    "updated_at",
		"ChatMessagePayload": "timestamp",
	} {
		if gotType := doc.Components.Schemas[schemaName].Properties[field]["type"]; gotType != "string" {
			t.Errorf("%s.%s type = %v, want string (RFC3339)", schemaName, field, gotType)
		}
	}
	if _, ok := doc.Components.Schemas["SearchUpdatedPayload"].Properties["id"]; !ok {
		t.Errorf("SearchUpdatedPayload missing unified id field")
	}
}

func TestJSONV2EncodesNilSliceAsEmptyArray(t *testing.T) {
	handler := NewHandler(WithDependencies(Dependencies{
		Search: &nilSliceSearchStub{},
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/searches", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/searches status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"items":[]`) {
		t.Fatalf("expected nil slice to encode as empty array, got %s", body)
	}
}

func TestJSONV2OmitsZeroTimeWithoutPointer(t *testing.T) {
	handler := NewHandler(WithDependencies(Dependencies{
		Search: &stubSearch{
			searches: map[string]SearchSessionDTO{
				"s1": {ID: "s1", Query: "test", Mode: "global"},
			},
			wishes: map[string]WishlistDTO{},
		},
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/searches/s1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/searches/s1 status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "last_hit_at") {
		t.Fatalf("expected zero last_hit_at to be omitted, got %s", rec.Body.String())
	}
}

func TestOpenAPISpecMatchesCommitted(t *testing.T) {
	handler, _ := NewAPI()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /openapi.json status = %d", rec.Code)
	}
	committed, err := os.ReadFile("../../web/openapi.json")
	if err != nil {
		t.Fatalf("read web/openapi.json: %v", err)
	}
	if !bytes.Equal(bytes.TrimSpace(rec.Body.Bytes()), bytes.TrimSpace(committed)) {
		t.Fatal("web/openapi.json is out of date; run: go run ./cmd/openapi-dump > web/openapi.json && (cd web && bun run gen:api)")
	}
}
