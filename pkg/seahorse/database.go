package seahorse

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

// maxIdleWALBytes is the size that the WAL file keeps after it was emptied. Without
// a limit it stays as large as the largest write ever was.
const maxIdleWALBytes = 4 << 20

// openDatabase opens the database file. The settings are part of the address, because
// every connection of the pool needs them; a PRAGMA statement reaches only one.
func openDatabase(path string) (*sql.DB, error) {
	settings := url.Values{}
	for _, pragma := range []string{
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
		// Deleted text is overwritten with zeros instead of staying in free pages.
		"secure_delete(1)",
		fmt.Sprintf("journal_size_limit(%d)", maxIdleWALBytes),
	} {
		settings.Add("_pragma", pragma)
	}
	// A transaction that reads first and writes later fails at once, without waiting,
	// when another chat wrote in between. All transactions here write.
	settings.Set("_txlock", "immediate")

	address := path
	if strings.Contains(path, "?") { // only possible outside Windows
		address = "file:" + strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
	}
	db, err := sql.Open("sqlite", address+"?"+settings.Encode())
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// emptyWAL moves everything into the database file and truncates the WAL file, which
// otherwise still contains old versions of changed pages. It reports an error when a
// reader or writer was in the way for the whole busy timeout.
func emptyWAL(ctx context.Context, db *sql.DB) error {
	var busy, logged, moved int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logged, &moved); err != nil {
		return err
	}
	if busy != 0 {
		return fmt.Errorf("the database is in use")
	}
	return nil
}

// tidyWAL is emptyWAL for moments when a failure does not matter: the next start
// tries again.
func tidyWAL(db *sql.DB, when string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := emptyWAL(ctx, db); err != nil {
		logger.WarnCF("seahorse", "Could not empty the WAL file", map[string]any{
			"when":  when,
			"error": err.Error(),
		})
	}
}
