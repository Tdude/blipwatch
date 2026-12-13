package digitraffic

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/Tdude/blipwatch/internal/picture"
)

const (
	broker          = "wss://" + host + ":443/mqtt"
	keepAlive       = 30 * time.Second
	longestRetry    = 60 * time.Second
	firstRetry      = time.Second
	disconnectWaitM = 250 // milliseconds to let the goodbye go out
)

// Listener is told what happens on the stream. Any of the three may be nil.
type Listener struct {
	Message   func(topic string, payload []byte)
	Connected func()
	Lost      func(err error)
}

// Stream connects to the MQTT stream in the background and keeps the picture up to date. It
// reconnects and subscribes again by itself. Positions also go to the sink, when one is given, and
// heard is called for every message that arrives, when it is given. The returned function ends it.
func Stream(p *picture.Picture, sink Sink, heard func(), user string, logf func(format string, args ...any)) (stop func(), err error) {
	return Listen(Listener{Message: func(topic string, payload []byte) {
		Apply(p, topic, payload, sink)
		if heard != nil {
			heard()
		}
	}}, user, logf)
}

// Listen connects to the stream and hands every message to the listener, until stop is called. It
// reconnects by itself and subscribes again each time.
func Listen(listener Listener, user string, logf func(format string, args ...any)) (stop func(), err error) {
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("feed: no name for the connection: %w", err)
	}
	onMessage := func(_ mqtt.Client, message mqtt.Message) {
		if listener.Message != nil {
			listener.Message(message.Topic(), message.Payload())
		}
	}
	options := mqtt.NewClientOptions().
		AddBroker(broker).
		SetClientID("blipwatch-" + hex.EncodeToString(random)).
		SetHTTPHeaders(http.Header{"Digitraffic-User": []string{user}}).
		SetKeepAlive(keepAlive).
		SetAutoReconnect(true).
		SetConnectRetry(true). // a failed first try is retried too, so a start without network still recovers
		SetConnectRetryInterval(firstRetry).
		SetMaxReconnectInterval(longestRetry).
		SetOnConnectHandler(func(client mqtt.Client) {
			logf("feed: connected")
			if listener.Connected != nil {
				listener.Connected()
			}
			token := client.Subscribe(subscription, 0, onMessage)
			go func() {
				token.Wait()
				if err := token.Error(); err != nil {
					logf("feed: could not subscribe: %v", err)
				}
			}()
		}).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			logf("feed lost: %v", err)
			if listener.Lost != nil {
				listener.Lost(err)
			}
		})
	client := mqtt.NewClient(options)
	client.Connect() // completes in the background; the handlers above report what happens
	return func() { client.Disconnect(disconnectWaitM) }, nil
}
