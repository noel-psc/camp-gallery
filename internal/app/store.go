package app

import (
	"database/sql"

	"sweet-camp/internal/config"
	"sweet-camp/internal/database"
)

func openStore(c config.Config) (*sql.DB, string, error) {
	db, backup, err := database.Open(c)
	if err != nil {
		return nil, "", err
	}
	if err := migrateLocalWorks(c.DataDir, db); err != nil {
		db.Close()
		return nil, "", err
	}
	return db, backup, nil
}
