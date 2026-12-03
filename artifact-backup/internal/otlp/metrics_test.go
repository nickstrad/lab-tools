package otlp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/backup"
)

func TestEmitRunMetrics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/metrics" {
			t.Error(r.Method, r.URL)
		}
		var data struct {
			Resources []struct {
				Scopes []struct {
					Metrics []metric `json:"metrics"`
				} `json:"scopeMetrics"`
			} `json:"resourceMetrics"`
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		measures := data.Resources[0].Scopes[0].Metrics
		if len(measures) != 4 || measures[1].Name != "artifact_backup_run_failed" || measures[1].Gauge.Points[0].Value != 1 {
			t.Errorf("wrong metrics: %+v", measures)
		}
		for _, p := range measures[0].Gauge.Points {
			stage := p.Attributes[2].Value["stringValue"]
			if (stage == "loaded" || stage == "store_failed") && p.Value != 1 {
				t.Errorf("%s=%v", stage, p.Value)
			}
		}
		w.Write([]byte("{}"))
	}))
	defer server.Close()
	start := time.Now()
	err := (Client{server.URL + "/v1/metrics"}).Emit(t.Context(), "test", "sync", start, start.Add(time.Second), backup.Stats{Loaded: 1, StoreFailed: 1}, true)
	if err != nil {
		t.Fatal(err)
	}
}
