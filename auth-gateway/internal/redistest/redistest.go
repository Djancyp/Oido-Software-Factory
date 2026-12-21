// Package redistest is an in-memory stand-in for Redis in tests: just the
// commands internal/session uses, so those tests run without a server.
package redistest

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/redis/go-redis/v9"
)

// Fake holds the data. Tests may read and change it directly.
type Fake struct {
	Values map[string]string
	TTLs   map[string]time.Duration
}

// New returns a client whose commands are answered by the Fake. Not safe for
// concurrent use.
func New() (*redis.Client, *Fake) {
	f := &Fake{Values: map[string]string{}, TTLs: map[string]time.Duration{}}
	c := redis.NewClient(&redis.Options{Addr: "fake"})
	c.AddHook(f)
	return c, f
}

func (f *Fake) DialHook(redis.DialHook) redis.DialHook {
	return func(context.Context, string, string) (net.Conn, error) {
		return nil, fmt.Errorf("redistest: no network")
	}
}

func (f *Fake) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error { return f.do(cmd) }
}

func (f *Fake) ProcessPipelineHook(redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(_ context.Context, cmds []redis.Cmder) error {
		var first error
		for _, cmd := range cmds {
			if err := f.do(cmd); err != nil && first == nil {
				first = err
			}
		}
		return first
	}
}

func (f *Fake) do(cmd redis.Cmder) error {
	args := cmd.Args()
	k := fmt.Sprint(args[1])
	v, ok := f.Values[k]
	switch cmd.Name() {
	case "set": // set key value ex seconds
		f.Values[k] = fmt.Sprint(args[2])
		f.TTLs[k] = seconds(args[4])
	case "get":
		if !ok {
			cmd.SetErr(redis.Nil)
			return redis.Nil
		}
		cmd.(*redis.StringCmd).SetVal(v)
	case "ttl":
		cmd.(*redis.DurationCmd).SetVal(f.TTLs[k])
	case "expire":
		f.TTLs[k] = seconds(args[2])
		cmd.(*redis.BoolCmd).SetVal(ok)
	case "del":
		delete(f.Values, k)
		delete(f.TTLs, k)
	default:
		err := fmt.Errorf("redistest: %s not supported", cmd.Name())
		cmd.SetErr(err)
		return err
	}
	return nil
}

func seconds(v any) time.Duration {
	var n int64
	fmt.Sscan(fmt.Sprint(v), &n)
	return time.Duration(n) * time.Second
}
