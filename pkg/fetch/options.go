package fetch

import (
	"errors"

	"github.com/samber/mo"

	"github.com/KonishchevDmitry/feedsd/pkg/browser"
)

type Option func(o *options)

type options struct {
	emulateBrowser   mo.Option[[]browser.QueryOption]
	emulateUserAgent bool
}

func (o *options) validate() error {
	if o.emulateBrowser.IsSome() && o.emulateUserAgent {
		return errors.New("conflicting fetch options")
	}
	return nil
}

func EmulateBrowser(queryOptions ...browser.QueryOption) Option {
	return func(o *options) {
		o.emulateBrowser = mo.Some(queryOptions)
	}
}

func EmulateUserAgent() Option {
	return func(o *options) {
		o.emulateUserAgent = true
	}
}
