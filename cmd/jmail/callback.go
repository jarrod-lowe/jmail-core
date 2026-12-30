package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"
)

var errPortInUse = errors.New("in use")

// listenLocal listens on this computer only. A browser may take localhost to be either address, so it needs both,
// if there is IPv6.
func listenLocal(port string) ([]net.Listener, error) {
	var listeners []net.Listener
	for _, at := range []struct{ network, host string }{{"tcp4", "127.0.0.1"}, {"tcp6", "::1"}} {
		l, err := net.Listen(at.network, net.JoinHostPort(at.host, port)) //nolint:noctx // it takes no time
		if at.network == "tcp6" && (errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT)) {
			continue // no IPv6 here
		}
		if err != nil {
			closeAll(listeners)
			if errors.Is(err, syscall.EADDRINUSE) {
				return nil, fmt.Errorf("port %s of this computer is %w by another program, and the login can only come back there: stop that program, or another `jmail login`", port, errPortInUse)
			}
			return nil, fmt.Errorf("the login can't come back to port %s of this computer: %w", port, err)
		}
		listeners = append(listeners, l)
	}
	return listeners, nil
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		_ = l.Close()
	}
}

// outcome is how the login in the browser ended.
type outcome struct {
	err error
	// leaving is whether the browser was logged in to Cognito, and was sent to log out.
	leaving bool
}

// browserReturn is the small web server that the browser comes back to. Any page or program on the computer can send
// it something, so only what has the right state counts.
type browserReturn struct {
	state  string
	logout string                  // where to send the browser once there is a code
	use    func(code string) error // makes a login of the code

	claim   sync.Once // for the one answer that counts
	ended   chan struct{}
	outcome outcome // once ended is closed
	last    sync.Once
	done    chan struct{} // the browser is logged out of Cognito
}

func newBrowserReturn(state, logout string, use func(string) error) *browserReturn {
	return &browserReturn{state: state, logout: logout, use: use, ended: make(chan struct{}), done: make(chan struct{})}
}

func (b *browserReturn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	switch {
	case r.Host != localHost: // another website can give its own name our address
		page(w, http.StatusForbidden, "This is not the address of jmail's login.")
	case r.Method != http.MethodGet:
		w.Header().Set("Allow", http.MethodGet)
		page(w, http.StatusMethodNotAllowed, "This page can only be read.")
	case r.URL.Path == "/callback":
		b.callback(w, r)
	case r.URL.Path == "/done":
		b.donePage(w)
	default:
		page(w, http.StatusNotFound, "There is no such page.")
	}
}

func (b *browserReturn) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code, refused := q.Get("code"), q.Get("error")
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(b.state)) != 1 || code == "" && refused == "" {
		page(w, http.StatusBadRequest, "This doesn't belong to the login that jmail is waiting for.")
		return
	}
	first := b.end(func() outcome {
		if refused != "" {
			return outcome{err: refusedLogin(refused, q.Get("error_description"))}
		}
		return outcome{err: b.use(code), leaving: true}
	})
	switch {
	case !first:
		page(w, http.StatusBadRequest, "This login was used already.")
	case b.outcome.leaving:
		http.Redirect(w, r, b.logout, http.StatusSeeOther)
	default:
		page(w, http.StatusOK, didNotWork)
	}
}

// end ends the login, the first time. After that it waits until it has ended, and gives false.
func (b *browserReturn) end(how func() outcome) (first bool) {
	b.claim.Do(func() {
		first = true
		b.outcome = how()
		close(b.ended)
	})
	return first
}

// wait gives how the login ended, or ends it if the context does so first. If the browser has just brought a code,
// it waits for what comes of that.
func (b *browserReturn) wait(ctx context.Context) outcome {
	select {
	case <-b.ended:
	case <-ctx.Done():
		b.end(func() outcome {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return outcome{err: errors.New("nobody logged in, and the time for it is over: run `jmail login` again")}
			}
			return outcome{err: errStopped}
		})
	}
	return b.outcome
}

func refusedLogin(name, description string) error {
	if description != "" {
		return fmt.Errorf("Cognito refused the login: %s (%s)", printable(name), printable(description))
	}
	return fmt.Errorf("Cognito refused the login: %s", printable(name))
}

const didNotWork = "The login didn't work. jmail says why, in the window where you started it. You can close this page."

func (b *browserReturn) donePage(w http.ResponseWriter) {
	select {
	case <-b.ended:
	default:
		page(w, http.StatusBadRequest, "The login hasn't ended yet.")
		return
	}
	if b.outcome.err != nil {
		page(w, http.StatusOK, didNotWork)
	} else {
		page(w, http.StatusOK, "You're logged in. You can close this page.")
	}
	b.last.Do(func() { close(b.done) })
}

// page shows one of our own sentences. It must never be given text from outside, as it doesn't escape anything.
func page(w http.ResponseWriter, status int, sentence string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"en\"><title>jmail</title><p>"+sentence+"</p></html>\n")
}

// serve answers the browser until stop is called, which lets it finish an answer that it is giving.
func (b *browserReturn) serve(listeners []net.Listener) (stop func()) {
	server := &http.Server{
		Handler:           b,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0), // it could have a code in it
	}
	for _, l := range listeners {
		go func() { _ = server.Serve(l) }()
	}
	return func() {
		// Browsers open connections that they may never use, so it doesn't wait long.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			_ = server.Close()
		}
	}
}
