package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

type reportCache interface {
	get(context.Context, uint64) []byte
	set(context.Context, uint64, []byte)
}

type redisCache struct {
	addr, prefix string
	idle         chan net.Conn
}

func newRedisCache(addr, prefix string) *redisCache {
	return &redisCache{addr, "stream:" + prefix + ":", make(chan net.Conn, 16)}
}

func (c *redisCache) get(ctx context.Context, revision uint64) []byte {
	body, _ := c.command(ctx, "GET", c.prefix+strconv.FormatUint(revision, 10))
	return body
}

func (c *redisCache) set(ctx context.Context, revision uint64, body []byte) {
	_, _ = c.command(ctx, "SET", c.prefix+strconv.FormatUint(revision, 10), string(body), "EX", "30")
}

func (c *redisCache) command(ctx context.Context, args ...string) ([]byte, error) {
	var conn net.Conn
	select {
	case conn = <-c.idle:
	default:
		var err error
		conn, err = (&net.Dialer{Timeout: 15 * time.Millisecond}).DialContext(ctx, "tcp", c.addr)
		if err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(15 * time.Millisecond)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, err
	}
	var request strings.Builder
	fmt.Fprintf(&request, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&request, "$%d\r\n%s\r\n", len(arg), arg)
	}
	_, err := io.WriteString(conn, request.String())
	var body []byte
	if err == nil {
		body, err = readReply(bufio.NewReader(conn))
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	select {
	case c.idle <- conn:
	default:
		conn.Close()
	}
	return body, nil
}

func readReply(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	if string(line) == "+OK\r\n" || string(line) == "$-1\r\n" {
		return nil, nil
	}
	if len(line) < 4 || line[0] != '$' || line[len(line)-2] != '\r' {
		return nil, fmt.Errorf("unexpected Redis response")
	}
	size, err := strconv.Atoi(string(line[1 : len(line)-2]))
	if err != nil || size < 0 || size > 65536 {
		return nil, fmt.Errorf("invalid Redis bulk response length")
	}
	body := make([]byte, size+2)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	if string(body[size:]) != "\r\n" {
		return nil, fmt.Errorf("invalid Redis bulk response terminator")
	}
	return body[:size], nil
}
