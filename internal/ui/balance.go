package ui

import (
	"errors"
	"net/http"

	"github.com/dinoderek/engine/internal/control"
)

func (u *upstream) readBalance(w http.ResponseWriter, r *http.Request) {
	out, err := u.call(r.Context(), control.Request{Op: "balance-show"})
	if err == nil && out.Balance == nil {
		err = errors.New("the control server sent no backend balance")
	}
	if err != nil {
		env, status := u.writeFailure(err)
		reply(w, status, env)
		return
	}
	reply(w, 200, Envelope{Data: out.Balance, Fetched: u.now().UTC()})
}
