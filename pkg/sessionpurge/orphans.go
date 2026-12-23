package sessionpurge

import (
	"context"
	"errors"
	"fmt"
)

type databaseStats struct {
	bytes, freeBytes int64
	messages         map[string]int // by session key
}

// ErrUncertain means that some chats could not be read, so nobody can say which records
// of the database still belong to one.
var ErrUncertain = errors.New("some chats could not be read")

// ErrChanged means that more would be deleted than the user agreed to.
var ErrChanged = errors.New("the number of chats has changed")

// Orphans describes the records in the search database that belong to no chat. Versions
// before 0.1.67 left them behind when a chat or an agent was deleted.
type Orphans struct {
	Chats    int `json:"chats"`
	Messages int `json:"messages"`
	// Kept is the number of chats in the database that still exist.
	Kept      int   `json:"kept"`
	Bytes     int64 `json:"bytes"`
	FreeBytes int64 `json:"free_bytes"`
	// Problems are the files and folders that make the count uncertain.
	Problems []string `json:"problems,omitempty"`
}

// orphanKeys returns the keys that no stored session uses, neither as its key or file
// name nor as an alias.
func orphanKeys(listing Listing, keys []string) []string {
	var orphans []string
	for _, key := range keys {
		if !anySession(listing.Sessions, func(s Session) bool { return s.names(key) }) {
			orphans = append(orphans, key)
		}
	}
	return orphans
}

// FindOrphans counts the records without a chat. dirs must be the sessions folders of
// all agents. It deletes nothing.
func FindOrphans(ctx context.Context, dirs []string) (Orphans, error) {
	var found Orphans
	databases := make([]databaseStats, 0, len(dirs))
	for _, dir := range uniqueDirs(dirs, nil) {
		stats, err := readDatabase(ctx, dir)
		if err != nil {
			return found, err
		}
		databases = append(databases, stats)
	}
	// A chat is written to its file before the database, so the files are read last.
	listing := List(dirs)
	found.Problems = listing.Problems
	for _, stats := range databases {
		found.Bytes += stats.bytes
		found.FreeBytes += stats.freeBytes
		found.Kept += len(stats.messages)
		keys := make([]string, 0, len(stats.messages))
		for key := range stats.messages {
			keys = append(keys, key)
		}
		for _, key := range orphanKeys(listing, keys) {
			found.Chats++
			found.Messages += stats.messages[key]
			found.Kept--
		}
	}
	return found, nil
}

// DeleteOrphans removes the records without a chat and shrinks the database files. It
// looks again for what is orphaned and refuses to delete more than agreed chats.
func DeleteOrphans(ctx context.Context, dirs []string, agreed int) (Result, error) {
	var result Result
	for _, dir := range uniqueDirs(dirs, nil) {
		chats := 0
		messages, err := purgeDatabase(ctx, dir, func(keys []string) ([]string, error) {
			listing := List(dirs)
			if len(listing.Problems) > 0 {
				return nil, fmt.Errorf("%w: %s", ErrUncertain, listing.Problems[0])
			}
			orphans := orphanKeys(listing, keys)
			if chats = len(orphans); result.Chats+chats > agreed {
				return nil, ErrChanged
			}
			return orphans, nil
		}, true)
		if err != nil {
			return result, err
		}
		result.Chats += chats
		result.Messages += messages
		if err := shrinkDatabase(ctx, dir); err != nil {
			return result, err
		}
	}
	return result, nil
}
