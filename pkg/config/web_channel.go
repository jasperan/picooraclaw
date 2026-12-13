// PicoOraClaw - built-in browser chat UI channel (pkg/channels/web).
//
// Registered as an extra channel type so a "web" entry in channel_list
// validates and decodes even in commands that do not import the channel
// package (agent, status, ...).

package config

// ChannelWeb is the channel type of the built-in web chat UI.
const ChannelWeb = "web"

// WebSettings configures the web chat UI channel. An empty Host binds
// 127.0.0.1; binding any non-loopback host requires a Token.
type WebSettings struct {
	Host  string       `json:"host,omitempty"  yaml:"-"               env:"PICOCLAW_CHANNELS_WEB_HOST"`
	Port  int          `json:"port,omitempty"  yaml:"-"               env:"PICOCLAW_CHANNELS_WEB_PORT"`
	Token SecureString `json:"token,omitzero"  yaml:"token,omitempty" env:"PICOCLAW_CHANNELS_WEB_TOKEN"`
}

func init() {
	RegisterChannelSettings(ChannelWeb, WebSettings{})
	registerSingletonChannel(ChannelWeb)
}
