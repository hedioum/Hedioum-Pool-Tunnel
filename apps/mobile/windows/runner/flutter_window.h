#ifndef RUNNER_FLUTTER_WINDOW_H_
#define RUNNER_FLUTTER_WINDOW_H_

#include <flutter/dart_project.h>
#include <flutter/encodable_value.h>
#include <flutter/flutter_view_controller.h>
#include <flutter/method_channel.h>

#include <windows.h>

#include <map>
#include <memory>
#include <string>

#include "win32_window.h"

// The Hedioum window: a Flutter view, and the "hedioum" channel of lib/desktop.dart.
class FlutterWindow : public Win32Window {
 public:
  explicit FlutterWindow(const flutter::DartProject& project);
  virtual ~FlutterWindow();

  // Started at login ("--hidden"): only the tray icon, until it is opened. Without a
  // tray icon the window shows after all.
  void SetStartHidden(bool hidden) { start_hidden_ = hidden; }

  // A second start of the program asks the running one to open its window.
  static UINT OpenMessage();

 protected:
  // Win32Window:
  bool OnCreate() override;
  void OnDestroy() override;
  LRESULT MessageHandler(HWND window, UINT const message, WPARAM const wparam,
                         LPARAM const lparam) noexcept override;

 private:
  using Result =
      std::unique_ptr<flutter::MethodResult<flutter::EncodableValue>>;

  void HandleCall(const flutter::MethodCall<flutter::EncodableValue>& call,
                  Result result);
  void Run(const flutter::EncodableMap& args, Result result);

  // The tray icon; see lib/tray.dart.
  bool TrayCall(const flutter::EncodableMap& args);
  bool AddTray();
  void UpdateTray();
  void RemoveTray();
  void TrayMenu(int x, int y);
  void OpenWindow();
  void Invoke(const char* method);

  flutter::DartProject project_;
  std::unique_ptr<flutter::FlutterViewController> flutter_controller_;
  std::unique_ptr<flutter::MethodChannel<flutter::EncodableValue>> channel_;
  // Runs of the tool that have not ended, by the id Dart gave them.
  std::map<int, Result> runs_;

  bool tray_added_ = false;
  HWND tray_window_ = nullptr;  // the icon's window; GetHandle() is gone in OnDestroy
  bool start_hidden_ = false;
  bool keep_ = false;  // closing the window leaves it in the tray
  bool on_ = false;
  bool rtl_ = false;
  std::wstring state_, action_, open_, quit_;
  HICON icon_on_ = nullptr;
  HICON icon_off_ = nullptr;
  UINT taskbar_created_ = 0;  // Explorer started again: the icon must be added again
};

#endif  // RUNNER_FLUTTER_WINDOW_H_
