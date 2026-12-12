package browser

import (
	"errors"
	"net/url"
	"time"

	"github.com/samber/mo"
)

type options struct {
	remoteURL mo.Option[string]

	headful                bool
	persistentData         mo.Option[string]
	allowSoftwareRendering bool
}

func getOptions(opts []Option) (options, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	local := o.headful || o.persistentData.IsPresent()
	if local && o.remoteURL.IsPresent() {
		return o, errors.New("mixed remote and local browser options")
	}

	return o, nil
}

type Option func(o *options)

func Remote(hostPort string) Option {
	return func(o *options) {
		url := url.URL{
			Scheme: "ws",
			Host:   hostPort,
		}
		o.remoteURL = mo.Some(url.String())
	}
}

func Headful() Option {
	return func(o *options) {
		o.headful = true
	}
}

func PersistentData(daemonName string) Option {
	return func(o *options) {
		o.persistentData = mo.Some(daemonName)
	}
}

func AllowSoftwareRendering() Option {
	return func(o *options) {
		o.allowSoftwareRendering = true
	}
}

type queryOptions struct {
	sleep          time.Duration
	screenshot     mo.Option[string]
	modifyResponse mo.Option[func(response *Response)]
}

type QueryOption func(o *queryOptions)

func Sleep(duration time.Duration) QueryOption {
	return func(o *queryOptions) {
		o.sleep = duration
	}
}

func Screenshot(path string) QueryOption {
	return func(o *queryOptions) {
		o.screenshot = mo.Some(path)
	}
}

func ModifyResponse(modifyResponse func(response *Response)) QueryOption {
	return func(o *queryOptions) {
		o.modifyResponse = mo.Some(modifyResponse)
	}
}
