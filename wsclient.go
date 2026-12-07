package main

// Минимальный клиент WebSocket (RFC 6455) на стандартной библиотеке — ровно
// то, что нужно для NDT7: рукопожатие по wss://, чтение бинарных и
// текстовых сообщений, ответ на ping и close, отправка бинарных сообщений.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Коды операций кадра.
const (
	wsCont   = 0x0
	wsText   = 0x1
	wsBinary = 0x2
	wsClose  = 0x8
	wsPing   = 0x9
	wsPong   = 0xA
)

type wsConn struct {
	c    net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	wbuf []byte
}

// wsHandshakeErr — сервер не перешёл на WebSocket (код HTTP-ответа).
type wsHandshakeErr struct{ code int }

func (e *wsHandshakeErr) Error() string { return fmt.Sprintf("websocket: HTTP %d", e.code) }

// wsDial открывает wss://-соединение с подпротоколом proto.
func wsDial(ctx context.Context, rawURL, proto string) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "wss" {
		return nil, fmt.Errorf("websocket: нужен wss://, а не %s", u.Scheme)
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 10 * time.Second},
		Config:    &tls.Config{ServerName: u.Hostname(), NextProtos: []string{"http/1.1"}},
	}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	var kb [16]byte
	_, _ = rand.Read(kb[:])
	key := base64.StdEncoding.EncodeToString(kb[:])
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	req := "GET " + u.RequestURI() + " HTTP/1.1\r\n" +
		"Host: " + u.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Sec-WebSocket-Protocol: " + proto + "\r\n" +
		"User-Agent: " + userAgent + "\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(conn, 64<<10)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body.Close()
		conn.Close()
		return nil, &wsHandshakeErr{resp.StatusCode}
	}
	h := sha1.Sum([]byte(key + wsGUID))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(h[:]) ||
		!strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		conn.Close()
		return nil, errors.New("websocket: неверный ответ на рукопожатие")
	}
	_ = conn.SetDeadline(time.Time{})
	return &wsConn{c: conn, br: br}, nil
}

func (w *wsConn) Close() error { return w.c.Close() }

// SetDeadline — общий срок чтения и записи.
func (w *wsConn) SetDeadline(t time.Time) { _ = w.c.SetDeadline(t) }

// write отправляет один кадр (fin) с маской клиента.
func (w *wsConn) write(op byte, payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	n := len(payload)
	hdr := make([]byte, 0, 14)
	hdr = append(hdr, 0x80|op)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	var mk [4]byte
	_, _ = rand.Read(mk[:])
	hdr = append(hdr, mk[:]...)
	if cap(w.wbuf) < n {
		w.wbuf = make([]byte, n)
	}
	buf := w.wbuf[:n]
	wsMask(buf, payload, mk)
	if _, err := w.c.Write(hdr); err != nil {
		return err
	}
	_, err := w.c.Write(buf)
	return err
}

// wsMask кладёт в dst payload, наложенный на ключ маски (по 8 байт за раз).
func wsMask(dst, src []byte, key [4]byte) {
	k8 := binary.LittleEndian.Uint64([]byte{key[0], key[1], key[2], key[3], key[0], key[1], key[2], key[3]})
	i := 0
	for ; i+8 <= len(src); i += 8 {
		binary.LittleEndian.PutUint64(dst[i:], binary.LittleEndian.Uint64(src[i:])^k8)
	}
	for ; i < len(src); i++ {
		dst[i] = src[i] ^ key[i&3]
	}
}

// WriteBinary отправляет бинарное сообщение.
func (w *wsConn) WriteBinary(p []byte) error { return w.write(wsBinary, p) }

// CloseNormal шлёт кадр закрытия с кодом 1000.
func (w *wsConn) CloseNormal() error { return w.write(wsClose, []byte{0x03, 0xE8}) }

// errWSClosed — сервер закрыл соединение кадром close (штатный конец теста).
var errWSClosed = errors.New("websocket: closed")

// ReadLoop читает сообщения до закрытия: байты бинарных сообщений
// сообщаются в onBinary по мере чтения (для скорости), текстовые — целиком
// в onText. Возвращает errWSClosed при штатном закрытии.
func (w *wsConn) ReadLoop(onBinary func(n int), onText func([]byte)) error {
	var cur byte // тип текущего (возможно, фрагментированного) сообщения
	var text []byte
	buf := make([]byte, 64<<10)
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0F
		masked := h[1]&0x80 != 0
		n := int64(h[1] & 0x7F)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return err
			}
			n = int64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return err
			}
			n = int64(binary.BigEndian.Uint64(b[:]) & (1<<63 - 1))
		}
		var mk [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mk[:]); err != nil {
				return err
			}
		}
		if op >= wsClose { // управляющий кадр: payload ≤ 125
			if n > 125 {
				return errors.New("websocket: длинный управляющий кадр")
			}
			p := make([]byte, n)
			if _, err := io.ReadFull(w.br, p); err != nil {
				return err
			}
			if masked {
				wsMask(p, p, mk)
			}
			switch op {
			case wsPing:
				if err := w.write(wsPong, p); err != nil {
					return err
				}
			case wsClose:
				_ = w.write(wsClose, p) // эхо закрытия
				return errWSClosed
			}
			continue
		}
		if op != wsCont {
			cur = op
		}
		if cur == wsText {
			if int64(len(text))+n > 1<<20 {
				return errors.New("websocket: слишком длинное текстовое сообщение")
			}
			start := len(text)
			text = append(text, make([]byte, n)...)
			if _, err := io.ReadFull(w.br, text[start:]); err != nil {
				return err
			}
			if masked {
				wsMask(text[start:], text[start:], mk)
			}
			if fin {
				if onText != nil {
					onText(text)
				}
				text = text[:0]
			}
			continue
		}
		for n > 0 {
			k, err := w.br.Read(buf[:min(int64(len(buf)), n)])
			n -= int64(k)
			if k > 0 && onBinary != nil {
				onBinary(k)
			}
			if err != nil {
				return err
			}
		}
	}
}
