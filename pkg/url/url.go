package url

import (
	"fmt"
	"net/url"
)

type URL = url.URL
type Values = url.Values

var Parse = url.Parse

func MustParse(value string) *url.URL {
	url, err := url.Parse(value)
	if err != nil {
		panic(fmt.Sprintf("Invalid URL: %s", value))
	}
	return url
}
