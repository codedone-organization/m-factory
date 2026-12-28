package tickets

import (
	"context"

	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tag is a label people put on jobs to group and find them. Each has its own
// colour, picked when the tag is first used.
type Tag struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

const (
	// MaxTagRunes bounds a tag's name.
	MaxTagRunes = 40
	// MaxTicketTags bounds the tags on one job.
	MaxTicketTags = 10
)

// ErrInvalidTag is a tag name the store refuses.
var ErrInvalidTag = errors.New("invalid tag")

// tagColors are the colours new tags take in turn. They read on the dark UI.
var tagColors = []string{
	"#a689f5", "#4cc38a", "#e5b044", "#ea7b73", "#5eb1ef",
	"#f08bc4", "#8fd14f", "#f2994a", "#2ec5c5", "#c4abff",
}

// NormalizeTag trims a tag name and collapses its inner spaces.
func NormalizeTag(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", fmt.Errorf("%w: a tag needs a name", ErrInvalidTag)
	}
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.Contains(name, ",") {
		return "", fmt.Errorf("%w: %q must be text without commas", ErrInvalidTag, name)
	}
	if utf8.RuneCountInString(name) > MaxTagRunes {
		return "", fmt.Errorf("%w: %q is longer than %d characters", ErrInvalidTag, name, MaxTagRunes)
	}
	return name, nil
}

// Tags lists every tag, by name.
func (s *Store) Tags(ctx context.Context) ([]Tag, error) {
	return loadTags(ctx, s.q())
}

func loadTags(ctx context.Context, q querier) ([]Tag, error) {
	rows, err := q.QueryContext(ctx, `SELECT name,color FROM tags ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tags := []Tag{}
	for rows.Next() {
		var tag Tag
		if err := rows.Scan(&tag.Name, &tag.Color); err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}

// SetTicketTags replaces a ticket's tags. A name that matches an existing tag,
// ignoring case, takes that tag; a new name creates a tag with the next colour.
func (s *Store) SetTicketTags(ctx context.Context, ticketID string, names []string) ([]Tag, error) {
	wanted := make([]string, 0, len(names))
	for _, name := range names {
		normalized, err := NormalizeTag(name)
		if err != nil {
			return nil, err
		}
		wanted = append(wanted, normalized)
	}
	var result []Tag
	err := s.inTx(ctx, func(tx querier) error {
		if _, err := s.loadTicketForUpdate(ctx, tx, ticketID); err != nil {
			return err
		}
		existing, err := loadTags(ctx, tx)
		if err != nil {
			return err
		}
		result = []Tag{}
		seen := map[string]bool{}
		now := stamp(s.now())
		for _, name := range wanted {
			tag, found := Tag{}, false
			for _, known := range existing {
				if strings.EqualFold(known.Name, name) {
					tag, found = known, true
					break
				}
			}
			if !found {
				tag = Tag{Name: name, Color: tagColors[len(existing)%len(tagColors)]}
				if _, err := tx.ExecContext(ctx, `INSERT INTO tags(name,color,created_at) VALUES(?,?,?)`, tag.Name, tag.Color, now); err != nil {
					return err
				}
				existing = append(existing, tag)
			}
			key := strings.ToLower(tag.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, tag)
		}
		if len(result) > MaxTicketTags {
			return fmt.Errorf("%w: a job takes at most %d tags", ErrInvalidTag, MaxTicketTags)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ticket_tags WHERE ticket_id=?`, ticketID); err != nil {
			return err
		}
		for _, tag := range result {
			if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_tags(ticket_id,tag) VALUES(?,?)`, ticketID, tag.Name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// TagsByTicketIDs returns each ticket's tags, by name.
func (s *Store) TagsByTicketIDs(ctx context.Context, ids []string) (map[string][]Tag, error) {
	byTicket := map[string][]Tag{}
	if len(ids) == 0 {
		return byTicket, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.q().QueryContext(ctx, `SELECT tt.ticket_id,t.name,t.color FROM ticket_tags tt JOIN tags t ON t.name=tt.tag
  WHERE tt.ticket_id IN (`+placeholders+`) ORDER BY tt.ticket_id,t.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var tag Tag
		if err := rows.Scan(&id, &tag.Name, &tag.Color); err != nil {
			return nil, err
		}
		byTicket[id] = append(byTicket[id], tag)
	}
	return byTicket, rows.Err()
}

// WithTags fills in the tags of each ticket.
func (s *Store) WithTags(ctx context.Context, found []Ticket) error {
	ids := make([]string, len(found))
	for i, ticket := range found {
		ids[i] = ticket.ID
	}
	byTicket, err := s.TagsByTicketIDs(ctx, ids)
	if err != nil {
		return err
	}
	for i := range found {
		found[i].Tags = byTicket[found[i].ID]
	}
	return nil
}
