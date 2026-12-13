package web

import (
	"fmt"

	"github.com/jasperan/picooraclaw/pkg/bus"
	"github.com/jasperan/picooraclaw/pkg/channels"
	"github.com/jasperan/picooraclaw/pkg/config"
)

const defaultPort = 8090

func init() {
	channels.RegisterFactory(
		config.ChannelWeb,
		func(channelName, _ string, cfg *config.Config, b *bus.MessageBus) (channels.Channel, error) {
			bc := cfg.Channels[channelName]
			if bc == nil {
				return nil, fmt.Errorf("channel %q: config not found", channelName)
			}
			decoded, err := bc.GetDecoded()
			if err != nil {
				return nil, err
			}
			settings := config.WebSettings{}
			if s, ok := decoded.(*config.WebSettings); ok && s != nil {
				settings = *s
			}
			if settings.Host == "" {
				settings.Host = "127.0.0.1"
			}
			if settings.Port == 0 {
				settings.Port = defaultPort
			}
			ch, err := NewChannel(settings, b)
			if err != nil {
				return nil, err
			}
			if channelName != config.ChannelWeb {
				ch.SetName(channelName)
			}
			ch.applyBackends()
			return ch, nil
		},
	)
}
