#ifndef RUNNER_FLUTTER_WINDOW_H_
#define RUNNER_FLUTTER_WINDOW_H_

#include <flutter/dart_project.h>
#include <flutter/encodable_value.h>
#include <flutter/flutter_view_controller.h>
#include <flutter/method_channel.h>

#include <map>
#include <memory>

#include "win32_window.h"

// The Hedioum window: a Flutter view, and the "hedioum" channel of lib/desktop.dart.
class FlutterWindow : public Win32Window {
 public:
  explicit FlutterWindow(const flutter::DartProject& project);
  virtual ~FlutterWindow();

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

  flutter::DartProject project_;
  std::unique_ptr<flutter::FlutterViewController> flutter_controller_;
  std::unique_ptr<flutter::MethodChannel<flutter::EncodableValue>> channel_;
  // Runs of the tool that have not ended, by the id Dart gave them.
  std::map<int, Result> runs_;
};

#endif  // RUNNER_FLUTTER_WINDOW_H_
