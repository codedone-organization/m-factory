package tickets

import (
	"strings"
	"testing"
)

func TestSearchPatternMatchesAnywhereAndTakesWildcardsLiterally(t *testing.T) {
	for text, want := range map[string]string{
		"Кнопка":     "%кнопка%",
		"  spaced  ": "%spaced%",
		`100%`:       `%100\%%`,
		"snake_case": `%snake\_case%`,
		`back\slash`: `%back\\slash%`,
		"":           "%%",
	} {
		if got := searchPattern(text); got != want {
			t.Errorf("searchPattern(%q) = %q, want %q", text, got, want)
		}
	}
	if got := []rune(searchPattern(strings.Repeat("я", 1000))); len(got) != maxSearchRunes+2 {
		t.Errorf("a long search is cut to %d characters, got %d", maxSearchRunes, len(got)-2)
	}
}

func TestSearchClauseKeepsEveryPlaceholderForPostgres(t *testing.T) {
	where, args := ticketWhere(TicketFilter{Search: "x"}, dialectPostgres.lowerFunc())
	rebound := dialectPostgres.rebind(where)
	if strings.Contains(rebound, "?") || !strings.Contains(rebound, "$5") || strings.Contains(rebound, "$6") {
		t.Errorf("rebound = %s", rebound)
	}
	if len(args) != 5 || !strings.Contains(rebound, "LOWER(title)") {
		t.Errorf("args = %v, clause = %s", args, rebound)
	}
}
