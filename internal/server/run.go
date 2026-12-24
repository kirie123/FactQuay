package server

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kirie123/FactQuay/internal/postgres"
)

// Run starts the server or executes an operator command.
func Run(args []string) {
	ctx := context.Background()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal("invalid DATABASE_URL")
	}
	defer db.Close()
	if len(args) > 0 {
		switch args[0] {
		case "init":
			if len(args) != 3 || !validID(args[1]) {
				log.Fatal("init TENANT personal|team|external")
			}
			mode := args[2]
			if mode != "team" && mode != "personal" && mode != "external" {
				log.Fatal("unknown mode")
			}
			_, err = db.Exec(ctx, "insert into tenants(id,personal,external_crm) values($1,$2,$3)", args[1], mode == "personal", mode == "external")
			check(err)
		case "migrate":
			_, err = db.Exec(ctx, postgres.Schema)
			check(err)
		case "issue", "rotate":
			if len(args) != 5 {
				log.Fatal("issue TENANT DOMAIN ACTOR ROLE")
			}
			t, d, a, k := args[1], args[2], args[3], args[4]
			if !(validRole(k) || k == "admin") || !validID(a) || !validID(t) || !validID(d) {
				log.Fatal("invalid identity")
			}
			token := uid()
			if args[0] == "rotate" {
				tag, e := db.Exec(ctx, "update identities set digest=$1,expires=now()+interval '24 hours' where tenant=$2 and domain=$3 and actor=$4 and kind=$5 and not revoked and sponsor is null", hash(token), t, d, a, k)
				check(e)
				if tag.RowsAffected() != 1 {
					log.Fatal("no active member")
				}
				fmt.Println(token)
				return
			}
			_, err = db.Exec(ctx, "insert into tenants(id) values($1) on conflict do nothing", t)
			check(err)
			_, err = db.Exec(ctx, "insert into identities values($1,$2,$3,$4,$5,now()+interval '24 hours',false)", hash(token), t, a, d, k)
			check(err)
			fmt.Println(token)
		default:
			log.Fatal("unknown command")
		}
		return
	}
	var elevated bool
	check(db.QueryRow(ctx, "select rolsuper or rolbypassrls from pg_roles where rolname=current_user").Scan(&elevated))
	if elevated {
		log.Fatal("runtime must not bypass RLS")
	}
	listen := os.Getenv("FQ_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:8077"
	}
	srv := http.Server{Addr: listen, Handler: newService(db), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: 30 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
