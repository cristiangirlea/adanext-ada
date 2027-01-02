package memory

import (
	"regexp"
	"strings"
)

// Look only for necessary evidence of the requested kind. This does not
// establish entailment or change a report into a reviewed check.
type factRule struct {
	request, support *regexp.Regexp
}

func fact(request, support string) factRule {
	// A colon separates a question from its subject. A hyphen can
	// continue a word, as in "how long-term storage works".
	return factRule{regexp.MustCompile(`(?i)^(?:` + request + `)(?:[^\pL\pN\p{Pd}_]|$)`), regexp.MustCompile("(?i)" + support)}
}

const (
	quantity = `(?:[0-9]+(?:[.,][0-9]+)*|zero|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety|hundred|thousand|million|billion|half|dozen)`
	// Keep an identifier like AX-17 or a version like v2.4 out of counts.
	amount   = `(?:^|[^\pL\pN_./#-])` + quantity
	interval = `(?:ns|us|µs|ms|s|sec|secs|min|mins|h|hr|hrs|d|(?:milli)?seconds?|minutes?|hours?|days?|weeks?|months?|years?)\b`
	duration = amount + `[ -]*` + interval + `|\b(?:an?|several|few|multiple) ` + interval +
		`|\b(?:until|overnight|indefinitely|forever|immediately|instantly|permanently)\b`
	length     = amount + `[ -]*(?:(?:kilo|centi|milli)?met(?:er|re)s?|km|cm|mm|m|feet|foot|inches|miles?)\b`
	recurrence = `\b(?:every|each|per) (?:` + quantity + ` ?|other )?(?:` + interval +
		`|(?:night|morning|evening|[a-z]+day)\b)|\b(?:once|twice|thrice|hourly|daily|nightly|weekly|monthly|quarterly|annually|yearly|always|never|whenever|continuously|periodically|on demand)\b`
)

var identifierLabel = regexp.MustCompile(`(?i)\b(?:ticket|issue|id|version)(?: number| no\.?)?[ :#]*$`)
var bareNumber = regexp.MustCompile(`(?i)^` + amount + `$`)

var recallFacts = []factRule{
	fact(`how often|how frequently`, recurrence),
	fact(`how (?:many|much) (?:time|`+interval+`)|what (?:is |was )?(?:the )?duration`, duration),
	fact(`how long`, duration+`|`+length),
	fact(`how much\b.*\b(?:costs?|paid|pay|charge[sd]?|price|fee|spend|spent)|what (?:is |was )?(?:the )?(?:price|cost|fee) (?:of|for)`,
		`[$€£¥]\s*`+quantity+`\b|`+amount+`\s*(?:[$€£¥]|(?:usd|eur|gbp|dollars?|euros?|pounds?|cents?)\b)|\b(?:free|complimentary|no charge|no cost|included|gratis|zero)\b`),
	fact(`what (?:percentage|percent)|how many percent`, amount+`\s*(?:%|percent\b|per cent\b)|\b(?:half|quarter|all|none)\b`),
}

// Check the specific requests above first, including "how many seconds".
var countRule = fact(`how many`, amount+`\b|\b(?:none|both|pair|single|double|triple|unlimited|several|multiple|dozens|hundreds|thousands)\b`)

type factRequest struct {
	query   string
	support *regexp.Regexp
	count   bool
}

func requestedFact(query string) *factRequest {
	query = strings.Join(strings.Fields(query), " ")
	plain := strings.TrimRight(query, "?")
	for _, rule := range recallFacts {
		if rule.request.MatchString(query) {
			return &factRequest{query: plain, support: rule.support}
		}
	}
	if countRule.request.MatchString(query) {
		return &factRequest{query: plain, support: countRule.support, count: true}
	}
	return nil
}

// Keep the full population for document frequencies and vector margins.
// Check each candidate separately before cutting either list for fusion.
func (f *factRequest) filter(list []ranked) []ranked {
	if f == nil {
		return list
	}
	kept := list[:0]
	for _, candidate := range list {
		text := candidate.row.Text
		if strings.EqualFold(strings.TrimRight(strings.Join(strings.Fields(text), " "), "?"), f.query) {
			continue
		}
		for _, match := range f.support.FindAllStringIndex(text, -1) {
			// A ticket number can precede a real count. Other rules already
			// require their own clues, such as "half" for a percentage.
			if f.count && bareNumber.MatchString(text[match[0]:match[1]]) && identifierLabel.MatchString(text[:match[0]]) {
				continue
			}
			candidate.witness = match[1]
			kept = append(kept, candidate)
			break
		}
	}
	return kept
}
