package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"
)

const healthTimeout = 5 * time.Second

// health asks the server running on this machine for its about answer: what a container's health
// check runs, since the image holds nothing but this program. It uses the server's own settings.
func health(env func(string) string, client *http.Client) error {
	port := defaultPort
	if text := env("BLIPWATCH_PORT"); text != "" {
		var err error
		if port, err = strconv.Atoi(text); err != nil || port < 1 || port > 65535 {
			return errors.New("BLIPWATCH_PORT must be a number between 1 and 65535")
		}
	}
	if client == nil {
		client = &http.Client{Timeout: healthTimeout}
	}
	response, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/api/about")
	if err != nil {
		return fmt.Errorf("no answer on port %d", port)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("port %d answered %d", port, response.StatusCode)
	}
	return nil
}
