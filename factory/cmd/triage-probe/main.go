// Command triage-probe runs the live triage probe (go test -run TestLive)
// with a project's stored TypeSafe key, so the key never leaves the server:
//
//	go run ./cmd/triage-probe <project-id>
package main

import (
	"context"
	"log"
	"os"
	"os/exec"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/triage"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: triage-probe <project-id>")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	var pid pgtype.UUID
	if err := pid.Scan(os.Args[1]); err != nil {
		log.Fatal(err)
	}
	var sealed []byte
	if err := db.QueryRow(ctx, "SELECT key_enc FROM project_triage WHERE project_id = $1", pid).Scan(&sealed); err != nil {
		log.Fatal("no key for that project: ", err)
	}
	keys, err := triage.LoadSealer(os.Getenv("TRIAGE_KEY_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	key, err := keys.Open(sealed, pid.Bytes[:])
	if err != nil {
		log.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-run", "TestLive", "-v", "./internal/triage")
	cmd.Env = append(os.Environ(), "TYPESAFE_API_KEY="+key)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
}
