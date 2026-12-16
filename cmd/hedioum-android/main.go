//go:build android

// Command hedioum-android is the Android app's engine: a library that the app's VPN
// service loads. It has the Mac client's service and engine in one process.
package main

/*
#cgo LDFLAGS: -llog
#include <jni.h>
#include <stdlib.h>

static inline const char *chars(JNIEnv *env, jstring s) { return (*env)->GetStringUTFChars(env, s, 0); }
static inline void freeChars(JNIEnv *env, jstring s, const char *c) { (*env)->ReleaseStringUTFChars(env, s, c); }
static inline jstring str(JNIEnv *env, const char *c) { return (*env)->NewStringUTF(env, c); }
static inline jsize len(JNIEnv *env, jbyteArray a) { return (*env)->GetArrayLength(env, a); }
static inline void bytes(JNIEnv *env, jbyteArray a, jsize n, void *to) { (*env)->GetByteArrayRegion(env, a, 0, n, to); }
*/
import "C"

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/client"
)

var (
	phone = client.NewPhone()
	app   *client.PhoneApp
)

func goString(env *C.JNIEnv, s C.jstring) string {
	c := C.chars(env, s)
	defer C.freeChars(env, s, c)
	return C.GoString(c)
}

// javaString passes v as JSON in ASCII: Java's "UTF-8" is not quite UTF-8.
func javaString(env *C.JNIEnv, v any) C.jstring {
	b, _ := json.Marshal(v)
	c := C.CString(ascii(b))
	defer C.free(unsafe.Pointer(c))
	return C.str(env, c)
}

// start opens the saved state in dir and serves the app on dir/service.sock; updates
// wait in the folder updates. It returns an error text, or "".
//
//export Java_com_hedioum_app_Core_start
func Java_com_hedioum_app_Core_start(env *C.JNIEnv, cls C.jclass, jdir C.jstring, jkey C.jbyteArray, jupdates C.jstring) C.jstring {
	dir, updates := goString(env, jdir), goString(env, jupdates)
	key := make([]byte, int(C.len(env, jkey)))
	if len(key) > 0 {
		C.bytes(env, jkey, C.jsize(len(key)), unsafe.Pointer(&key[0]))
	}
	return javaString(env, start(dir, key, updates))
}

func start(dir string, key []byte, updates string) string {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err.Error()
	}
	log, err := client.OpenLog(dir)
	if err != nil {
		return err.Error()
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	// Where a crash of this library leaves its trace.
	crash := filepath.Join(dir, "crash.log")
	if fi, err := os.Stat(crash); err == nil && fi.Size() > 256<<10 {
		_ = os.Remove(crash)
	}
	if f, err := os.OpenFile(crash, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_ = unix.Dup3(int(f.Fd()), 2, 0)
		f.Close()
	}
	if app, err = client.NewPhoneApp(dir, key, phone); err != nil {
		slog.Error("cannot start", "err", err)
		return err.Error()
	}
	app.Updates(updates)
	slog.Info("service started", "version", client.Version)
	go func() {
		err := app.Run(context.Background(), filepath.Join(dir, "service.sock"))
		slog.Error("service stopped", "err", err)
	}()
	return ""
}

// request answers one request of the service itself.
//
//export Java_com_hedioum_app_Core_request
func Java_com_hedioum_app_Core_request(env *C.JNIEnv, cls C.jclass, jreq C.jstring) C.jstring {
	var req client.AppRequest
	if err := json.Unmarshal([]byte(goString(env, jreq)), &req); err != nil {
		return javaString(env, client.Response{Error: err.Error()})
	}
	return javaString(env, app.Do(req))
}

// network tells which network the phone uses: a client.Network as JSON.
//
//export Java_com_hedioum_app_Core_network
func Java_com_hedioum_app_Core_network(env *C.JNIEnv, cls C.jclass, jnet C.jstring) {
	var n client.Network
	if json.Unmarshal([]byte(goString(env, jnet)), &n) == nil {
		phone.SetNetwork(n)
	}
}

// next blocks until the service has something to do: a client.PhoneCall as JSON.
//
//export Java_com_hedioum_app_Core_next
func Java_com_hedioum_app_Core_next(env *C.JNIEnv, cls C.jclass) C.jstring {
	return javaString(env, phone.Next())
}

// answer passes the TUN's descriptor and its ownership, or -1.
//
//export Java_com_hedioum_app_Core_answer
func Java_com_hedioum_app_Core_answer(env *C.JNIEnv, cls C.jclass, fd C.jint) { phone.Answer(int(fd)) }

// about adds what the service knows about the phone to the user's reports.
//
//export Java_com_hedioum_app_Core_about
func Java_com_hedioum_app_Core_about(env *C.JNIEnv, cls C.jclass, text C.jstring) {
	phone.SetReport(goString(env, text))
}

func main() {}
