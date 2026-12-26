package device

import (
	"context"
	"encoding/json"
	"net/http"
)

// TotalFree is the free memory summed over all devices, in bytes.
// The split planner uses it to decide how much of the model a worker can hold.
func (i Info) TotalFree() uint64 {
	var n uint64
	for _, d := range i.Devices {
		n += d.MemFree
	}
	return n
}

// Marshal / Unmarshal: the same JSON goes into beacons, /v1/status and state.json.
func (i Info) Marshal() ([]byte, error) { return json.Marshal(i) }

func Unmarshal(data []byte) (Info, error) {
	var i Info
	err := json.Unmarshal(data, &i)
	return i, err
}

// Handler serves GET requests with the Info that get returns, as JSON.
// Errors use the API's form: {"error": {"code": "...", "message": "..."}}.
func Handler(get func(ctx context.Context) (Info, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		info, err := get(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "probe_failed", err.Error())
			return
		}
		json.NewEncoder(w).Encode(info)
	}
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
