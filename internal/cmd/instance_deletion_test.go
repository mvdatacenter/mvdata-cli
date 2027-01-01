package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func setFastCLIInstanceDeletePolling(t *testing.T) {
	t.Helper()
	origInitial := instanceDeletePollInitial
	origMax := instanceDeletePollMax
	instanceDeletePollInitial = time.Millisecond
	instanceDeletePollMax = 2 * time.Millisecond
	t.Cleanup(func() {
		instanceDeletePollInitial = origInitial
		instanceDeletePollMax = origMax
	})
}

func TestInstanceDeleteWaitTimeoutConstant(t *testing.T) {
	want := 65 * time.Minute
	if instanceDeleteWaitTimeout != want {
		t.Fatalf("instanceDeleteWaitTimeout is %v, want %v", instanceDeleteWaitTimeout, want)
	}
}

func TestInstanceDeleteWithoutWaitSaysBeingDeleted(t *testing.T) {
	var deleteCalls atomic.Int32
	var getCalls atomic.Int32

	out, err := executeWithServer(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/instances/web-01":
			deleteCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/instances/web-01":
			getCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}, "instance", "delete", "--name", "web-01")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := deleteCalls.Load(); got != 1 {
		t.Fatalf("DELETE called %d times, want 1", got)
	}
	if got := getCalls.Load(); got != 0 {
		t.Fatalf("GET called %d times without --wait, want 0", got)
	}
	want := "Instance \"web-01\" is being deleted\n"
	if out != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
}

func TestInstanceDeleteWait_GoesLate(t *testing.T) {
	setFastCLIInstanceDeletePolling(t)

	var deleteCalls atomic.Int32
	var getCalls atomic.Int32

	out, err := executeWithServer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete && r.URL.Path == "/instances/web-late":
			deleteCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/instances/web-late":
			n := getCalls.Add(1)
			if n < 4 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":   "web-late",
					"status": "stopping",
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"statusCode": 404,
				"message":    "Instance web-late does not exist",
			})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}, "instance", "delete", "--name", "web-late", "--wait")
	if err != nil {
		t.Fatalf("unexpected error waiting for late deletion: %v", err)
	}
	if got := deleteCalls.Load(); got != 1 {
		t.Fatalf("DELETE called %d times, want 1", got)
	}
	if got := getCalls.Load(); got != 4 {
		t.Fatalf("GET called %d times, want 4 (3 stopping responses before 404)", got)
	}
	want := "Instance \"web-late\" deleted\n"
	if out != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
}

func TestInstanceDeleteWait_Cases(t *testing.T) {
	cases := []struct {
		name           string
		deleteStatus   int
		getStatus      int
		cancelAfterGet int32
		wantErrSubstr  string
		wantOut        string
		wantGets       int32
	}{
		{
			name:         "gone immediately on first poll",
			deleteStatus: http.StatusNoContent,
			getStatus:    http.StatusNotFound,
			wantOut:      "Instance \"web-case\" deleted\n",
			wantGets:     1,
		},
		{
			name:          "delete server error fails without polling",
			deleteStatus:  http.StatusInternalServerError,
			wantErrSubstr: "deleting instance:",
			wantGets:      0,
		},
		{
			name:          "poll server error stops waiting and reports error",
			deleteStatus:  http.StatusNoContent,
			getStatus:     http.StatusInternalServerError,
			wantErrSubstr: `checking whether instance "web-case" is deleted`,
			wantGets:      1,
		},
		{
			name:           "context expiry while stopping reports instance name and status",
			deleteStatus:   http.StatusNoContent,
			getStatus:      http.StatusOK,
			cancelAfterGet: 2,
			wantErrSubstr:  `waiting for instance "web-case" to be deleted (last status "stopping")`,
			wantGets:       2,
		},
		{
			name:           "in-flight cancel on first poll reports instance name without empty status",
			deleteStatus:   http.StatusNoContent,
			getStatus:      http.StatusOK,
			cancelAfterGet: 1,
			wantErrSubstr:  `waiting for instance "web-case" to be deleted: context canceled`,
			wantGets:       1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setFastCLIInstanceDeletePolling(t)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)

			var getCalls atomic.Int32
			server := startMockServer(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodDelete && r.URL.Path == "/instances/web-case":
					w.WriteHeader(tc.deleteStatus)
					if tc.deleteStatus >= 400 {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"statusCode": tc.deleteStatus,
							"message":    "delete failed",
						})
					}
				case r.Method == http.MethodGet && r.URL.Path == "/instances/web-case":
					n := getCalls.Add(1)
					if tc.cancelAfterGet > 0 && n >= tc.cancelAfterGet {
						cancel()
						<-r.Context().Done()
						return
					}
					w.WriteHeader(tc.getStatus)
					if tc.getStatus == http.StatusOK {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"name":   "web-case",
							"status": "stopping",
						})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"statusCode": tc.getStatus,
						"message":    "get response",
					})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			t.Cleanup(server.Close)

			root := newRootCmd()
			var stdout, stderr bytes.Buffer
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(withAuth(server.URL, "instance", "delete", "--name", "web-case", "--wait"))

			err := root.ExecuteContext(ctx)
			if tc.wantErrSubstr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if stdout.String() != tc.wantOut {
					t.Fatalf("stdout = %q, want %q", stdout.String(), tc.wantOut)
				}
			} else {
				if err == nil {
					t.Fatalf("expected error containing %q, got none", tc.wantErrSubstr)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstr) {
					t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErrSubstr)
				}
			}

			if got := getCalls.Load(); got != tc.wantGets {
				t.Fatalf("GET called %d times, want %d", got, tc.wantGets)
			}
		})
	}
}
