package query

import (
	"errors"
	"fmt"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"github.com/KonishchevDmitry/feedsd/pkg/url"
)

func HTMLOrError(selection *goquery.Selection) string {
	var result strings.Builder

	for _, node := range selection.Nodes {
		if err := html.Render(&result, node); err != nil {
			return fmt.Sprintf("[Failed to render the HTML: %s]", err)
		}
	}

	return result.String()
}

func Classes(selection *goquery.Selection) ([]string, error) {
	if len(selection.Nodes) != 1 || selection.Nodes[0].Type != html.ElementNode {
		return nil, errors.New("invalid selection to obtain node classes")
	}

	var classes []string

	for _, attr := range selection.Nodes[0].Attr {
		if attr.Key == "class" {
			for class := range strings.SplitSeq(attr.Val, " ") {
				if class != "" {
					classes = append(classes, class)
				}
			}
		}
	}

	return classes, nil
}

func Description(block *goquery.Selection, baseURL *url.URL) (string, error) {
	if length := block.Length(); length == 0 {
		return "", errors.New("got an empty selection instead of description block")
	} else if length > 1 {
		return "", fmt.Errorf(
			"got a selection with multiple elements instead of description block:\n%s",
			HTMLOrError(block))
	}

	block = block.Clone()
	block.Find("script").Remove()

	if err := ForEach(block.Find("a"), func(link *goquery.Selection) error {
		if href, ok := link.Attr("href"); ok && href != "" {
			if href, ok := rewriteHTMLURL(baseURL, href); ok {
				link.SetAttr("href", href)
			}
		}
		return nil
	}); err != nil {
		return "", err
	}

	if err := ForEach(block.Find("img"), func(image *goquery.Selection) error {
		if src, ok := image.Attr("src"); ok && src != "" {
			if src, ok := rewriteHTMLURL(baseURL, src); ok {
				image.SetAttr("src", src)
			}
		}
		return nil
	}); err != nil {
		return "", err
	}

	return block.Html()
}

// HTML may contain URL which can't be parsed, so just don't rewrite them. A real example of such URL on https://t-j.ru/fuel-fee-blizhniy-vostok/:
// "https://www.reuters.com/business/energy/iata-chief-says-jet-fuel-supply-could-take-months-recover-after-hormuz-reopening-2026-04-08/#:~:text=Fuel%2C%20typically%20airlines'%20second%2Dlargest%20cost%20after%20labour%2C%20accounts%20for%20about%2027%%20of%20operating%20expenses.%20Jet%20fuel%20prices%20have%20more%20than%20%E2%80%8Bdoubled%20since%20the%20conflict%20erupted%2C%20far%20outpacing%20a%20roughly%2050%%20rise%20in%20crude%20prices%20before%20the%20ceasefire."
func rewriteHTMLURL(baseURL *url.URL, htmlURL string) (string, bool) {
	rewrittenURL, err := url.Get(baseURL, htmlURL)
	if err != nil {
		return "", false
	}
	return rewrittenURL.String(), true
}
