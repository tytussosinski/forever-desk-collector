package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"foreverdesk/assets"
	"foreverdesk/internal/catalog"
	"foreverdesk/internal/config"
	"foreverdesk/internal/storage"
	"foreverdesk/internal/web"
)

func fatalWait(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "\n[BLAD KRYTYCZNY] "+format+"\n", args...)
	if runtime.GOOS == "windows" {
		fmt.Fprintln(os.Stderr, "\nNacisnij Enter, aby zamknac okno...")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	os.Exit(1)
}

func resolveDataDir(flagVal string) string {
	if strings.TrimSpace(flagVal) != "" {
		return flagVal
	}
	exe, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exe)
		// SQLite file locking fails on Windows UNC / WSL 9p shares (\\wsl.localhost\...);
		// automatically store config & DB in local Windows %LOCALAPPDATA%\ForeverDesk.
		if runtime.GOOS == "windows" && strings.HasPrefix(exeDir, `\\`) {
			if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
				return filepath.Join(localApp, "ForeverDesk")
			}
			if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
				return filepath.Join(cfgDir, "ForeverDesk")
			}
		}
		return exeDir
	}
	return "."
}

func openListener(preferred string) (net.Listener, string, error) {
	if preferred != "" {
		if ln, err := net.Listen("tcp", preferred); err == nil {
			return ln, preferred, nil
		}
	}
	for p := 8787; p <= 8799; p++ {
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		if ln, err := net.Listen("tcp", addr); err == nil {
			return ln, addr, nil
		}
	}
	return nil, "", fmt.Errorf("nie mozna otworzyc zadnego lokalnego portu (8787-8799)")
}

func main() {
	dataDirFlag := flag.String("data-dir", "", "Directory for config.json and foreverdesk.db")
	noBrowser := flag.Bool("no-browser", false, "Do not auto-open browser on startup")
	flag.Parse()

	dataDir := resolveDataDir(*dataDirFlag)
	cfgPath := filepath.Join(dataDir, "config.json")
	dbPath := filepath.Join(dataDir, "foreverdesk.db")

	cfgMgr, err := config.LoadManager(cfgPath)
	if err != nil {
		fatalWait("load config (%s): %v", cfgPath, err)
	}

	f, err := assets.FS.Open("forever_catalog.json.gz")
	if err != nil {
		fatalWait("open embedded catalog: %v", err)
	}
	cat, err := catalog.LoadGzip(f)
	f.Close()
	if err != nil {
		fatalWait("load catalog: %v", err)
	}

	store, err := storage.Open(dbPath)
	if err != nil {
		fatalWait("open sqlite (%s): %v", dbPath, err)
	}
	defer store.Close()

	app := web.NewApp(cfgMgr, cat, store, assets.FS)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, addr, err := openListener(cfgMgr.Get().ListenAddr)
	if err != nil {
		fatalWait("listen: %v", err)
	}
	url := "http://" + addr

	fmt.Println("============================================================")
	fmt.Println("  ForeverDesk — WoW Forever Quantitative Gold Engine")
	fmt.Printf("  Adres w przegladarce: %s\n", url)
	fmt.Printf("  Katalog danych/DB:    %s\n", dataDir)
	fmt.Printf("  Baza gry:             WoW Forever %s (%d itemow, %d przepisow)\n", cat.Build, len(cat.Items), len(cat.Recipes))
	fmt.Println("  Zamknij to okno, aby wylaczyc silnik w tle.")
	fmt.Println("============================================================")

	// Run bootstrap & background loops asynchronously so HTTP & browser open immediately
	go app.StartBackgroundLoops(ctx)

	srv := &http.Server{
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if !*noBrowser && runtime.GOOS == "windows" {
		go func() {
			time.Sleep(350 * time.Millisecond)
			if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start(); err != nil {
				_ = exec.Command("cmd", "/c", "start", "", url).Start()
			}
		}()
	}

	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()

	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Printf("server error: %v", err)
		fatalWait("server error: %v", err)
	}
}
