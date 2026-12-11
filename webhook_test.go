package intersdk

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

var brt = time.FixedZone("BRT", -3*3600)

// fakeInter answers the OAuth and webhook endpoints the way Inter does. Like Inter, it returns
// at most pageSize callbacks a request, whatever pagination is asked for, with the total found.
type fakeInter struct {
	t         *testing.T
	callbacks []Notification
	pageSize  int
	// throttled is how many callback requests get 429 before the next one is answered.
	throttled int

	mu       sync.Mutex
	requests []*http.Request
}

func (f *fakeInter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r)
	f.mu.Unlock()

	switch r.URL.Path {
	case "/oauth/v2/token":
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "token", "expires_in": 3600})
	case "/cobranca/v3/cobrancas/webhook":
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	case "/cobranca/v3/cobrancas/webhook/callbacks":
		if f.throttled > 0 {
			f.throttled--
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		f.callbacksPage(w, r.URL.Query())
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeInter) callbacksPage(w http.ResponseWriter, q url.Values) {
	from, errFrom := time.Parse(callbackTimeLayout, q.Get("dataHoraInicio"))
	to, errTo := time.Parse(callbackTimeLayout, q.Get("dataHoraFim"))
	if errFrom != nil || errTo != nil || to.Before(from) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(WebhookError{Title: "Dados inválidos.", StatusCode: 400, Violations: []Violations{{Reason: "Não foi possível converter o valor.", Property: "dataHoraInicio"}}})
		return
	}

	var found []Notification
	for _, n := range f.callbacks {
		if n.NotificationTime.Before(from) || n.NotificationTime.After(to) {
			continue
		}
		if code := q.Get("codigoSolicitacao"); code != "" && n.Payload[0].RequestCode != code {
			continue
		}
		found = append(found, n)
	}

	page := found
	if len(page) > f.pageSize {
		page = page[:f.pageSize]
	}
	_ = json.NewEncoder(w).Encode(CallBackSend{TotalItems: len(found), TotalPages: (len(found) + f.pageSize - 1) / f.pageSize, Data: page})
}

func (f *fakeInter) callbackRequests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()

	var got []*http.Request
	for _, r := range f.requests {
		if r.URL.Path == "/cobranca/v3/cobrancas/webhook/callbacks" {
			got = append(got, r)
		}
	}
	return got
}

func newFakeInter(t *testing.T, f *fakeInter) Inter {
	t.Helper()
	return newFakeInterWith(t, f, nil)
}

// newFakeInterWith lets a test answer some paths itself: extra returns true when it answered.
func newFakeInterWith(t *testing.T, f *fakeInter, extra func(http.ResponseWriter, *http.Request) bool) Inter {
	t.Helper()
	f.t = t
	var handler http.Handler = f
	if extra != nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !extra(w, r) {
				f.ServeHTTP(w, r)
			}
		})
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	i, err := New("", "", "client", "secret", nil, WithLocalEnv(srv.URL), WithDisableTLS())
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func callback(at time.Time, code string) Notification {
	return Notification{NotificationTime: at, Send: true, HttpStatusCode: 200, Payload: []WebhookPayload{{RequestCode: code, Status: ChargeStatusPaid}}}
}

func TestGetAllCallbackSend(t *testing.T) {
	day := time.Date(2026, 12, 7, 0, 0, 0, 0, brt)

	// Invoice 17674: Inter delivered its payment on 2026-12-07 at 16:21.
	t.Run("asks Inter for the callbacks of a period at its own address", func(t *testing.T) {
		f := &fakeInter{pageSize: 20, callbacks: []Notification{callback(day.Add(16*time.Hour+21*time.Minute), "5fbba24a")}}
		i := newFakeInter(t, f)

		code := "5fbba24a"
		got, err := i.GetAllCallbackSend(Queries{StartDate: day, EndDate: day.Add(24*time.Hour - time.Millisecond), SolicitacionCode: &code})
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalItems != 1 || len(got.Data) != 1 || got.Data[0].Payload[0].RequestCode != "5fbba24a" {
			t.Fatalf("callbacks = %+v", got)
		}

		q := f.callbackRequests()[0].URL.Query()
		if q.Get("dataHoraInicio") != "2026-12-07T00:00:00.000-03:00" || q.Get("dataHoraFim") != "2026-12-07T23:59:59.999-03:00" || q.Get("codigoSolicitacao") != "5fbba24a" {
			t.Fatalf("query = %v", q)
		}
	})

	t.Run("an error from Inter is returned", func(t *testing.T) {
		i := newFakeInter(t, &fakeInter{pageSize: 20})

		_, err := i.GetAllCallbackSend(Queries{StartDate: day.Add(time.Hour), EndDate: day})
		if err == nil {
			t.Fatal("want an error for a period Inter cannot read")
		}
	})
}

func TestGetCallbacks(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, brt)
	noWait(t)

	// 2026-12-10: Inter sent 32 callbacks within the minute after 09:00, the boletos it cleared.
	t.Run("reads every callback of a busy period, past Inter's page size", func(t *testing.T) {
		burst := day.Add(9*time.Hour + 42*time.Second)
		f := &fakeInter{pageSize: 2, callbacks: []Notification{
			callback(day.Add(3*time.Hour), "a"),
			callback(burst, "b"),
			callback(burst.Add(40*time.Millisecond), "c"),
			callback(burst.Add(41*time.Millisecond), "d"),
			callback(day.Add(16*time.Hour), "e"),
		}}
		i := newFakeInter(t, f)

		got, err := i.GetCallbacks(day, day.Add(24*time.Hour-time.Millisecond), "")
		if err != nil {
			t.Fatal(err)
		}

		var codes []string
		for _, n := range got {
			codes = append(codes, n.Payload[0].RequestCode)
		}
		if len(codes) != 5 || codes[0] != "a" || codes[4] != "e" {
			t.Fatalf("callbacks = %v", codes)
		}
	})

	t.Run("waits out Inter's rate limit", func(t *testing.T) {
		f := &fakeInter{pageSize: 20, throttled: 2, callbacks: []Notification{callback(day.Add(time.Hour), "a")}}
		i := newFakeInter(t, f)

		got, err := i.GetCallbacks(day, day.Add(24*time.Hour-time.Millisecond), "")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("callbacks = %d", len(got))
		}
	})

	t.Run("an inverted period is refused", func(t *testing.T) {
		i := newFakeInter(t, &fakeInter{pageSize: 20})

		if _, err := i.GetCallbacks(day.Add(time.Hour), day, ""); err == nil {
			t.Fatal("want an error")
		}
	})
}

func TestDeleteWebhook(t *testing.T) {
	f := &fakeInter{pageSize: 20}
	i := newFakeInter(t, f)

	if _, err := i.DeleteWebhook(); err != nil {
		t.Fatal(err)
	}
}

// noWait makes the pauses between requests instant for the test.
func noWait(t *testing.T) {
	t.Helper()
	previous := sleep
	sleep = func(time.Duration) {}
	t.Cleanup(func() { sleep = previous })
}
