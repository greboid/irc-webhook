package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/csmith/envflag/v2"
	"github.com/csmith/slogflags"
	"github.com/greboid/irc-bot/v5/plugins"
	"github.com/greboid/irc-bot/v5/rpc"
)

var (
	RPCHost         = flag.String("rpc-host", "localhost", "gRPC server to connect to")
	RPCPort         = flag.Int("rpc-port", 8001, "gRPC server port")
	RPCToken        = flag.String("rpc-token", "", "gRPC authentication token")
	Channel         = flag.String("channel", "", "Channel to send messages to")
	AllowedChannels = flag.String("allowed-channels", "", "Comma-separated list of allowed channels")
	DBPath          = flag.String("db-path", "/data/db", "Path to token database")
	AdminKey        = flag.String("admin-key", "", "Admin key for API")
	db              *DB
	helper          *plugins.PluginHelper
	WebPathPrefix   = "webhook"
)

func main() {
	envflag.Parse()
	slogflags.Logger(slogflags.WithSetDefault(true))
	slog.Info("Starting webhook plugin")
	if *AdminKey == "" {
		slog.Error("Admin key must be set")
		os.Exit(1)
	}
	var err error
	db, err = NewDB(*DBPath)
	if err != nil {
		slog.Error("Unable to open database", "error", err)
		os.Exit(1)
	}
	helper, err = plugins.NewHelper(fmt.Sprintf("%s:%d", *RPCHost, uint16(*RPCPort)), *RPCToken)
	if err != nil {
		slog.Error("Unable to create helper", "error", err)
		os.Exit(1)
	}
	err = helper.RegisterWebhook(WebPathPrefix, handleWebhook)
	if err != nil {
		slog.Error("Unable to register webhook", "error", err)
		os.Exit(1)
	}
}

func checkAuth(request *rpc.HttpRequest) (bool, error) {
	for index := range request.Header {
		if strings.ToLower(request.Header[index].Key) == "x-api-key" {
			if request.Header[index].Value == "" {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(request.Header[index].Value), []byte(*AdminKey)) == 1 {
				return true, nil
			}
			if db.CheckUser(request.Header[index].Value) {
				return false, nil
			}
		}
	}
	return false, errors.New("unauthorized")
}

func checkChannel(channel string) (string, error) {
	if channel == "" {
		// No channel specified, use the default
		return *Channel, nil
	}

	if *AllowedChannels == "*" {
		// Any channel is allowed, use whatever we're given
		return channel, nil
	}

	channels := strings.Split(strings.ToLower(*AllowedChannels), ",")
	if slices.Contains(channels, strings.ToLower(channel)) {
		return channel, nil
	} else {
		return "", errors.New("unauthorized channel")
	}
}

func handleWebhook(request *rpc.HttpRequest) *rpc.HttpResponse {
	slog.Info("Received webhook", "path", request.Path)
	path := strings.ToLower(request.Path)
	path = strings.TrimPrefix(path, "/")
	path = strings.TrimPrefix(path, WebPathPrefix)
	path = strings.TrimPrefix(path, "/")
	if strings.HasPrefix(path, "sendmessage") {
		if _, err := checkAuth(request); err != nil {
			return &rpc.HttpResponse{
				Body:   []byte(err.Error()),
				Status: http.StatusUnauthorized,
			}
		}
		return sendMessage(request)
	}
	if strings.HasPrefix(path, "keys") {
		admin, err := checkAuth(request)
		if err != nil {
			return &rpc.HttpResponse{
				Body:   []byte(err.Error()),
				Status: http.StatusUnauthorized,
			}
		}
		if admin {
			return handleAdminKeys(request)
		}
	}
	return &rpc.HttpResponse{
		Body:   []byte("Not found"),
		Status: http.StatusNotFound,
	}
}

func handleAdminKeys(request *rpc.HttpRequest) *rpc.HttpResponse {
	switch request.Method {
	case "POST":
		body := &HookBody{}
		err := json.Unmarshal(request.Body, body)
		if err != nil {
			return &rpc.HttpResponse{
				Body:   []byte("Unable to decode"),
				Status: http.StatusBadRequest,
			}
		}
		return addKey(body.Message)
	case "GET":
		return listKeys()
	case "DELETE":
		body := &HookBody{}
		err := json.Unmarshal(request.Body, body)
		if err != nil {
			return &rpc.HttpResponse{
				Body:   []byte("Unable to decode"),
				Status: http.StatusBadRequest,
			}
		}
		return deleteKey(body.Message)
	default:
		return &rpc.HttpResponse{
			Body:   []byte("Unknown action"),
			Status: http.StatusBadRequest,
		}
	}
}

func listKeys() *rpc.HttpResponse {
	users, err := db.getUsers()
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to get keys"),
			Status: http.StatusInternalServerError,
		}
	}
	userJson, err := json.Marshal(&users)
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to get keys"),
			Status: http.StatusInternalServerError,
		}
	}
	return &rpc.HttpResponse{
		Body: userJson,
		Header: []*rpc.HttpHeader{{
			Key:   "Content-Type",
			Value: "application/json",
		}},
		Status: http.StatusOK,
	}
}

func addKey(key string) *rpc.HttpResponse {
	if key == "" {
		return &rpc.HttpResponse{
			Body:   []byte("Key must not be empty"),
			Status: http.StatusBadRequest,
		}
	}
	users, err := db.getUsers()
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to add key"),
			Status: http.StatusInternalServerError,
		}
	}
	if slices.Contains(users, key) {
		return &rpc.HttpResponse{
			Body:   []byte("User exists"),
			Status: http.StatusNoContent,
		}
	}
	err = db.CreateUser(key)
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to add key"),
			Status: http.StatusInternalServerError,
		}
	}
	return &rpc.HttpResponse{
		Body:   []byte("User added"),
		Status: http.StatusOK,
	}
}

func deleteKey(key string) *rpc.HttpResponse {
	users, err := db.getUsers()
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to delete key"),
			Status: http.StatusInternalServerError,
		}
	}
	if !slices.Contains(users, key) {
		return &rpc.HttpResponse{
			Body:   []byte("User not found"),
			Status: http.StatusNotFound,
		}
	}
	err = db.DeleteUser(key)
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to delete key"),
			Status: http.StatusInternalServerError,
		}
	}
	return &rpc.HttpResponse{
		Body:   []byte("User deleted"),
		Status: http.StatusOK,
	}
}

func sendMessage(request *rpc.HttpRequest) *rpc.HttpResponse {
	body := &HookBody{}
	err := json.Unmarshal(request.Body, body)
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to decode"),
			Status: http.StatusBadRequest,
		}
	}

	channel, err := checkChannel(body.Channel)
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte(err.Error()),
			Status: http.StatusUnauthorized,
		}
	}

	err = helper.SendChannelMessage(channel, body.Message)
	if err != nil {
		return &rpc.HttpResponse{
			Body:   []byte("Unable to send"),
			Status: http.StatusInternalServerError,
		}
	}
	return &rpc.HttpResponse{
		Body:   []byte("Delivered"),
		Status: http.StatusOK,
	}
}

type HookBody struct {
	Message string
	Channel string
}
