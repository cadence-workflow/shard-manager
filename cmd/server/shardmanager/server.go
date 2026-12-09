package shardmanager

import (
	"context"
	"errors"
	"fmt"
	stdLog "log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/urfave/cli/v3"
	"go.uber.org/fx"
	"go.uber.org/multierr"

	"github.com/cadence-workflow/shard-manager/common/config"
	"github.com/cadence-workflow/shard-manager/common/service"

	_ "go.uber.org/automaxprocs" // defines automaxpocs for dockerized usage.
)

// validServices is the list of all valid Shard Manager services
var validServices = service.ShortNames(service.List)
var defaultServices = service.ShortNames(service.ListWithRing)

func isValidService(in string) bool {
	for _, s := range validServices {
		if s == in {
			return true
		}
	}
	return false
}

// BuildCLI is the main entry point for the Shard Manager server
func BuildCLI(releaseVersion string, gitRevision string) *cli.Command {
	version := fmt.Sprintf(" Release version: %v \n"+
		"   Build commit: %v",
		releaseVersion, gitRevision)

	app := &cli.Command{}
	app.Name = "shard-manager-server"
	app.Usage = "Shard Manager server"
	app.Version = version
	app.Flags = []cli.Flag{
		&cli.StringFlag{
			Name:    "root",
			Aliases: []string{"r"},
			Value:   ".",
			Usage:   "root directory of execution environment",
			Sources: cli.EnvVars(config.EnvKeyRoot, config.LegacyEnvKeyRoot),
		},
		&cli.StringFlag{
			Name:    "config",
			Aliases: []string{"c"},
			Value:   "config",
			Usage:   "config dir is a path relative to root, or an absolute path",
			Sources: cli.EnvVars(config.EnvKeyConfigDir, config.LegacyEnvKeyConfigDir),
		},
		&cli.StringFlag{
			Name:    "env",
			Aliases: []string{"e"},
			Value:   "development",
			Usage:   "runtime environment",
			Sources: cli.EnvVars(config.EnvKeyEnvironment, config.LegacyEnvKeyEnvironment),
		},
		&cli.StringFlag{
			Name:    "zone",
			Aliases: []string{"az"},
			Value:   "",
			Usage:   "availability zone",
			Sources: cli.EnvVars(config.EnvKeyAvailabilityZone, config.LegacyEnvKeyAvailabilityZone),
		},
	}

	app.Commands = []*cli.Command{
		{
			Name:    "start",
			Aliases: []string{""},
			Usage:   "start Shard Manager server",
			Flags: []cli.Flag{
				&cli.StringFlag{
					Name:    "services",
					Aliases: []string{"s"},
					Value:   strings.Join(defaultServices, ","),
					Usage:   "list of services to start",
				},
			},
			Action: func(_ context.Context, c *cli.Command) error {
				host, err := os.Hostname()
				if err != nil {
					return fmt.Errorf("get hostname: %w", err)
				}

				appCtx := appContext{
					CfgContext: config.Context{
						Environment: getEnvironment(c),
						Zone:        getZone(c),
					},
					ConfigDir: getConfigDir(c),
					RootDir:   getRootDir(c),
					HostName:  host,
				}

				services := getServices(c)

				return runServices(
					services,
					func(serviceName string) fxAppInterface {
						return fx.New(
							fx.Module(serviceName,
								_commonModule,
								fx.Provide(
									func() appContext {
										return appCtx
									},
								),
								Module(serviceName),
							),
						)
					},
				)
			},
		},
	}

	return app
}

func runServices(services []string, appBuilder func(serviceName string) fxAppInterface) error {
	stoppedWg := &sync.WaitGroup{}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errChan := make(chan error, len(services))

	for _, serv := range services {
		stoppedWg.Add(1)
		go func(s string) {
			defer stoppedWg.Done()
			fxApp := appBuilder(s)

			//  If any of the start hooks return an error, Start short-circuits, calls Stop, and returns the inciting error.
			if err := fxApp.Start(ctx); err != nil {
				// If any of the apps fails to start, immediately cancel the context so others will also stop.
				cancel()
				errChan <- fmt.Errorf("service %s start: %w", s, err)
				return
			}

			select {
			// Block until FX receives a shutdown signal
			case <-fxApp.Done():
			}

			// Stop the application
			err := fxApp.Stop(ctx)
			if err != nil {
				errChan <- fmt.Errorf("service %s stop: %w", s, err)
			}
		}(serv)
	}
	go func() {
		stoppedWg.Wait()
		// After stoppedWg unblocked all services are stopped to we no longer wait for errors.
		close(errChan)
	}()

	var resErrors error
	for err := range errChan {
		// skip canceled errors, since they are caused by context cancelation and only focus on actual errors.
		if err != nil && !errors.Is(err, context.Canceled) {
			resErrors = multierr.Append(resErrors, err)
		}
	}
	if resErrors != nil {
		return resErrors
	}
	return nil
}

type appContext struct {
	fx.Out

	CfgContext config.Context
	ConfigDir  string `name:"config-dir"`
	RootDir    string `name:"root-dir"`
	HostName   string `name:"hostname"`
}

func getEnvironment(c *cli.Command) string {
	return strings.TrimSpace(c.String("env"))
}

func getZone(c *cli.Command) string {
	return strings.TrimSpace(c.String("zone"))
}

// getServices parses the services arg from cli
// and returns a list of services to start
func getServices(c *cli.Command) []string {
	val := strings.TrimSpace(c.String("services"))
	tokens := strings.Split(val, ",")

	if len(tokens) == 0 {
		stdLog.Fatal("list of services is empty")
	}

	for _, t := range tokens {
		if !isValidService(t) {
			stdLog.Fatalf("invalid service `%v` in service list [%v]", t, val)
		}
	}

	return tokens
}

func getConfigDir(c *cli.Command) string {
	return constructPathIfNeed(getRootDir(c), c.String("config"))
}

func getRootDir(c *cli.Command) string {
	dirpath := c.String("root")
	if len(dirpath) == 0 {
		cwd, err := os.Getwd()
		if err != nil {
			stdLog.Fatalf("os.Getwd() failed, err=%v", err)
		}
		return cwd
	}
	return dirpath
}

// constructPathIfNeed would append the dir as the root dir
// when the file wasn't absolute path.
func constructPathIfNeed(dir string, file string) string {
	if !filepath.IsAbs(file) {
		return dir + "/" + file
	}
	return file
}

type fxAppInterface interface {
	Start(context.Context) error
	Stop(context.Context) error
	Done() <-chan os.Signal
}
