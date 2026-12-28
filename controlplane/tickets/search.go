package tickets

import (
	"database/sql/driver"
	"strings"

	"modernc.org/sqlite"
)

// maxSearchRunes caps a search text so a pasted wall of text cannot become a
// huge LIKE pattern.
const maxSearchRunes = 200

func init() {
	// SQLite's LOWER and LIKE fold the case of ASCII letters only, so a search
	// for "архив" would not find "Архив". unicode_lower folds every letter.
	sqlite.MustRegisterDeterministicScalarFunction("unicode_lower", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch value := args[0].(type) {
		case string:
			return strings.ToLower(value), nil
		case []byte:
			return strings.ToLower(string(value)), nil
		default:
			return value, nil
		}
	})
}

// lowerFunc is the SQL function that lowercases text for a search, in every
// language, on this database.
func (d dbDialect) lowerFunc() string {
	if d == dialectPostgres {
		return "LOWER"
	}
	return "unicode_lower"
}

// searchPattern turns the text a person typed into a LIKE pattern that matches
// it anywhere, whatever its case, with %, _ and \ taken literally.
func searchPattern(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) > maxSearchRunes {
		runes = runes[:maxSearchRunes]
	}
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(string(runes)))
	return "%" + escaped + "%"
}

// searchClause matches a ticket whose title, ID, repository, tags or pull
// request number contains the search text. lower is the dialect's lowercasing
// function.
func searchClause(lower string) string {
	like := func(column string) string { return lower + "(" + column + `) LIKE ? ESCAPE '\'` }
	return "(" + strings.Join([]string{
		like("title"),
		like("id"),
		like("repo"),
		like("COALESCE(CAST(pr_number AS TEXT),'')"),
		"id IN (SELECT ticket_id FROM ticket_tags WHERE " + like("tag") + ")",
	}, " OR ") + ")"
}

// searchArgs repeats the search pattern once for each placeholder in
// searchClause.
func searchArgs(text string) []any {
	pattern := searchPattern(text)
	return []any{pattern, pattern, pattern, pattern, pattern}
}
