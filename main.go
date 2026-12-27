// Command logvoyant browses and diagnoses Kubernetes logs in the browser.
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/SwaroopShenoy/LogVoyant/internal/ai"
	"github.com/SwaroopShenoy/LogVoyant/internal/server"
)

//go:embed internal/web/ui
var uiFiles embed.FS

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "logvoyant:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "start":
			args = args[1:]
		case "version", "--version":
			fmt.Println("logvoyant", version)
			return nil
		}
	}

	fl := flag.NewFlagSet("logvoyant", flag.ContinueOnError)
	port := fl.Int("port", 3100, "port on 127.0.0.1")
	kubeconfig := fl.String("kubeconfig", "", "kubeconfig file (default $KUBECONFIG or ~/.kube/config)")
	kubeContext := fl.String("context", "", "kubeconfig context")
	namespace := fl.String("namespace", "", "namespace to show first")
	provider := fl.String("ai", "", "AI provider: anthropic, openai, groq or ollama (default: off)")
	model := fl.String("ai-model", "", "AI model")
	baseURL := fl.String("ai-url", "", "base URL of a compatible AI API")
	apiKey := fl.String("ai-key", "", "AI API key; prefer the environment variable, as other users can see command lines")
	keyFile := fl.String("ai-key-file", "", "file that contains only the AI API key")
	open := fl.Bool("open", false, "open the browser")
	fl.Usage = func() {
		fmt.Fprint(fl.Output(), "Usage: logvoyant [flags]\n       logvoyant version\n\nFlags:\n")
		fl.PrintDefaults()
		fmt.Fprint(fl.Output(), "\nAI keys are read from ANTHROPIC_API_KEY, OPENAI_API_KEY or GROQ_API_KEY,\nor from LOGVOYANT_AI_KEY for a custom --ai-url.\nScripts can choose the access token with LOGVOYANT_TOKEN (16+ characters).\nAll options: https://github.com/SwaroopShenoy/LogVoyant/blob/main/docs/CLI.md\n")
	}
	if err := fl.Parse(args); err != nil {
		return err
	}
	if fl.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fl.Arg(0))
	}

	if *apiKey != "" && *keyFile != "" {
		return errors.New("use --ai-key-file or --ai-key, not both")
	}
	key := *apiKey
	if key != "" {
		log.Print("Warning: a key given with --ai-key shows in the process list and your shell history. Use an environment variable or --ai-key-file instead.")
	}
	if *keyFile != "" {
		var err error
		if key, err = readKeyFile(*keyFile); err != nil {
			return err
		}
	}
	if key == "" {
		key = os.Getenv("LOGVOYANT_AI_KEY")
	}
	settings, err := ai.FromEnv(ai.Settings{Provider: *provider, Model: *model, BaseURL: *baseURL, Key: key})
	if err != nil {
		return err
	}
	if *provider == "" && (*model != "" || *baseURL != "" || *apiKey != "" || *keyFile != "") {
		return errors.New("--ai-model, --ai-url, --ai-key and --ai-key-file need --ai")
	}

	// Without it, other users of this machine could use the API as you.
	token := os.Getenv("LOGVOYANT_TOKEN")
	if token == "" {
		token = rand.Text()
	} else if len(token) < 16 {
		return errors.New("LOGVOYANT_TOKEN must be at least 16 characters")
	}

	prefsPath := server.PrefsPath()
	prefs := server.LoadPrefs(prefsPath)
	if *kubeconfig != "" {
		prefs = server.Prefs{Kubeconfig: *kubeconfig}
	} else if os.Getenv("KUBECONFIG") != "" {
		prefs.Kubeconfig = os.Getenv("KUBECONFIG")
	}
	if *kubeContext != "" {
		prefs.Context, prefs.Namespace, prefs.AllNamespaces = *kubeContext, "", false
	}
	if *namespace != "" {
		prefs.Namespace, prefs.KeepNamespace = *namespace, true
	}

	// A mistyped context must not silently connect somewhere else.
	if *kubeContext != "" {
		if err := server.CheckContext(prefs.Kubeconfig, *kubeContext); err != nil {
			return err
		}
	}

	ui, err := fs.Sub(uiFiles, "internal/web/ui")
	if err != nil {
		return err
	}
	// Loopback only: this serves your cluster's logs over plain HTTP.
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := server.New(ui, prefsPath, prefs, settings, token)
	defer app.Close()
	srv := &http.Server{
		Handler:           app.Handler(ctx),
		ReadHeaderTimeout: 10 * time.Second,
		// Cancel open streams on shutdown.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	address := fmt.Sprintf("http://%s", listener.Addr())
	log.Printf("LogVoyant %s. Open %s/#token=%s", version, address, url.QueryEscape(token))
	if settings.Enabled() {
		log.Printf("AI: %s %s. Data is sent to %s only after you review and confirm it.", settings.Provider, settings.Model, settings.BaseURL)
	}
	if *open {
		openBrowser(address + "/?ticket=" + app.LaunchTicket())
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

func openBrowser(address string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	case "darwin":
		cmd = exec.Command("open", address)
	default:
		cmd = exec.Command("xdg-open", address)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("Could not open a browser: %v", err)
		return
	}
	go cmd.Wait()
}
