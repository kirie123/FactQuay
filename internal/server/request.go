package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kirie123/FactQuay/internal/api"
)

type M = api.M

func validID(id string) bool { return api.ValidID(id) }

func uid() string { return rand.Text() }

func hash(s string) []byte { v := sha256.Sum256([]byte(s)); return v[:] }

type fault struct {
	status int
	code   string
}

func fail(n int, s string) { panic(fault{n, s}) }

func check(err error) {
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			fail(404, "NOT_FOUND")
		}
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			switch pg.Code {
			case "23505":
				fail(409, "CONFLICT")
			case "22001", "22003", "22007", "22008", "22P02", "22P05", "23514":
				fail(422, "INVALID_INPUT")
			}
		}
		panic(err)
	}
}

func require(b bool) {
	if !b {
		fail(422, "INVALID_INPUT")
	}
}

type request struct {
	personal, externalCRM bool
	sponsor, purpose      string
	pending               []change
	context.Context
	tx                                        pgx.Tx
	tenant, domain, actor, role, op, key, rid string
	input                                     M
	status                                    int
}

func (q *request) allow(roles ...string) {
	for _, v := range roles {
		if v == q.role {
			return
		}
	}
	fail(403, "FORBIDDEN")
}

func (q *request) row(s string, a ...any) pgx.Row { return q.tx.QueryRow(q, s, a...) }

func (q *request) exec(s string, a ...any) { _, err := q.tx.Exec(q, s, a...); check(err) }
