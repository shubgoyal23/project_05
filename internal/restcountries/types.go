package restcountries

import "encoding/json"

// Country is the subset of a REST Countries v5 country record this service
// reads. The client asks the API for only these fields (response_fields),
// which keeps each response small.
type Country struct {
	Names      Names      `json:"names"`
	Capitals   []Capital  `json:"capitals"`
	Currencies []Currency `json:"currencies"`
	Population int64      `json:"population"`
}

// Names holds the names a country is known by.
type Names struct {
	Common     string   `json:"common"`
	Official   string   `json:"official"`
	Alternates []string `json:"alternates"`
}

// Capital is one capital city. Countries with several capitals flag the role
// of each one; single-capital countries mark theirs as primary.
type Capital struct {
	Name       string            `json:"name"`
	Attributes CapitalAttributes `json:"attributes"`
}

// CapitalAttributes holds the role flags of a capital. Only Primary is used.
type CapitalAttributes struct {
	Primary bool `json:"primary"`
}

// Currency is a currency used in a country.
type Currency struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Symbol string `json:"symbol"`
}

// searchResponse is the envelope of a successful v5 search:
//
//	{"data": {"objects": [...], "meta": {...}}}
//
// Requests made with the public demo key also carry a "_demo" block and
// return a fixed sample country, whatever the query.
type searchResponse struct {
	Data struct {
		Objects []Country       `json:"objects"`
		Demo    json.RawMessage `json:"_demo"`
	} `json:"data"`
}

// errorResponse is the body of a v5 error:
//
//	{"errors": [{"message": "...", "code": "general.auth_key_missing"}]}
type errorResponse struct {
	Errors []struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"errors"`
}
