package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// command is the parsed form of one invocation:
//
//	taildeploy [-config path] <verb> [args]
type command struct {
	verb        string
	configPath  string
	project     string
	ref         string
	dir         string // build <dir>
	name        string // up --name / down|open|resume <name>
	temporary   bool   // up --temporary
	noTemporary bool   // up --no-temporary
	days        int    // up --days N (0 means the default)
	projectSub  string // project add|ls|rm
	projectName string // project add|rm
	repoURL     string // project add
	serviceSub  string // service install|uninstall
}

// temporaryOverride is the tri-state temporary flag: nil when neither
// --temporary nor --no-temporary was given, so the project's own default
// applies; otherwise the explicit choice. A request must be able to say "off"
// over a project that defaults to temporary, which is what --no-temporary is
// for.
func (c *command) temporaryOverride() *bool {
	switch {
	case c.temporary:
		v := true
		return &v
	case c.noTemporary:
		v := false
		return &v
	default:
		return nil
	}
}

// configPathFrom resolves the config path: the -config flag (already applied
// by parseArgs via a value flag), else $TAILDEPLOY_CONFIG, else the default.
func configPathFrom(getenv func(string) string) string {
	if getenv != nil {
		if v := getenv("TAILDEPLOY_CONFIG"); v != "" {
			return v
		}
	}
	return "./taildeploy.toml"
}

// parseArgs parses the global flag (stdlib flag package only) and the
// subcommand and its positional arguments. The `up` subcommand's --name may
// follow its positionals, which the stdlib flag package does not support, so
// that one optional flag is extracted by hand; every flag that can appear
// before the subcommand goes through flag.FlagSet.
func parseArgs(args []string, getenv func(string) string) (*command, error) {
	cmd := &command{configPath: configPathFrom(getenv)}

	fs := flag.NewFlagSet("taildeploy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cmd.configPath, "config", cmd.configPath, "path to the taildeploy TOML config")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, flag.ErrHelp
		}
		return nil, err
	}

	rest := fs.Args()
	if len(rest) == 0 {
		return nil, errors.New("missing command")
	}
	cmd.verb = rest[0]
	rest = rest[1:]

	switch cmd.verb {
	case "build":
		if len(rest) != 3 {
			return nil, errors.New("build: want <project> <ref> <dir>")
		}
		cmd.project, cmd.ref, cmd.dir = rest[0], rest[1], rest[2]

	case "up":
		var pos []string
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--name" || a == "-name":
				if i+1 >= len(rest) {
					return nil, errors.New("up: --name requires a value")
				}
				cmd.name = rest[i+1]
				i++
			case strings.HasPrefix(a, "--name="):
				cmd.name = strings.TrimPrefix(a, "--name=")
			case strings.HasPrefix(a, "-name="):
				cmd.name = strings.TrimPrefix(a, "-name=")
			case a == "--temporary" || a == "-temporary":
				cmd.temporary = true
			case a == "--no-temporary" || a == "-no-temporary":
				cmd.noTemporary = true
			case a == "--days" || a == "-days":
				if i+1 >= len(rest) {
					return nil, errors.New("up: --days requires a value")
				}
				n, err := strconv.Atoi(rest[i+1])
				if err != nil {
					return nil, fmt.Errorf("up: --days %q is not a number", rest[i+1])
				}
				cmd.days = n
				i++
			case strings.HasPrefix(a, "--days=") || strings.HasPrefix(a, "-days="):
				v := strings.TrimPrefix(strings.TrimPrefix(a, "--days="), "-days=")
				n, err := strconv.Atoi(v)
				if err != nil {
					return nil, fmt.Errorf("up: --days %q is not a number", v)
				}
				cmd.days = n
			default:
				pos = append(pos, a)
			}
		}
		if len(pos) < 1 || len(pos) > 2 {
			return nil, errors.New("up: want <project> [branch] [--name N] [--temporary|--no-temporary] [--days N]")
		}
		cmd.project = pos[0]
		if len(pos) == 2 {
			cmd.ref = pos[1]
		}

	case "down", "open", "resume":
		if len(rest) != 1 {
			return nil, fmt.Errorf("%s: want <name>", cmd.verb)
		}
		cmd.name = rest[0]

	case "ls", "serve":
		if len(rest) != 0 {
			return nil, fmt.Errorf("%s: takes no arguments", cmd.verb)
		}

	case "project":
		if len(rest) == 0 {
			return nil, errors.New("project: want add|ls|rm")
		}
		cmd.projectSub = rest[0]
		sub := rest[1:]
		switch cmd.projectSub {
		case "add":
			if len(sub) != 2 {
				return nil, errors.New("project add: want <name> <url>")
			}
			cmd.projectName, cmd.repoURL = sub[0], sub[1]
		case "rm":
			if len(sub) != 1 {
				return nil, errors.New("project rm: want <name>")
			}
			cmd.projectName = sub[0]
		case "ls":
			if len(sub) != 0 {
				return nil, errors.New("project ls: takes no arguments")
			}
		default:
			return nil, fmt.Errorf("project: unknown subcommand %q", cmd.projectSub)
		}

	case "service":
		if len(rest) == 0 {
			return nil, errors.New("service: want install|uninstall")
		}
		cmd.serviceSub = rest[0]
		if cmd.serviceSub != "install" && cmd.serviceSub != "uninstall" {
			return nil, fmt.Errorf("service: unknown subcommand %q", cmd.serviceSub)
		}
		if len(rest) != 1 {
			return nil, fmt.Errorf("service %s: takes no arguments", cmd.serviceSub)
		}

	default:
		return nil, fmt.Errorf("unknown command %q", cmd.verb)
	}

	return cmd, nil
}
