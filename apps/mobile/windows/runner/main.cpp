#include <flutter/dart_project.h>
#include <flutter/flutter_view_controller.h>
#include <windows.h>

#include <algorithm>

#include "flutter_window.h"
#include "utils.h"

int APIENTRY wWinMain(_In_ HINSTANCE instance, _In_opt_ HINSTANCE prev,
                      _In_ wchar_t *command_line, _In_ int show_command) {
  // One window per user: a second start shows the first.
  HANDLE once = ::CreateMutexW(nullptr, TRUE, L"Local\\HedioumWindow");
  if (once != nullptr && ::GetLastError() == ERROR_ALREADY_EXISTS) {
    HWND old = ::FindWindowW(L"FLUTTER_RUNNER_WIN32_WINDOW", L"Hedioum");
    if (old != nullptr) {
      ::ShowWindow(old, SW_RESTORE);
      ::SetForegroundWindow(old);
    }
    return EXIT_SUCCESS;
  }

  // Attach to console when present (e.g., 'flutter run').
  ::AttachConsole(ATTACH_PARENT_PROCESS);

  ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);

  flutter::DartProject project(L"data");
  std::vector<std::string> command_line_arguments = GetCommandLineArguments();
  project.set_dart_entrypoint_arguments(std::move(command_line_arguments));

  FlutterWindow window(project);
  // As tall as the design wants, but never taller than the screen's free area.
  RECT work{0, 0, 0, 800};
  ::SystemParametersInfoW(SPI_GETWORKAREA, 0, &work, 0);
  HDC screen = ::GetDC(nullptr);
  const double scale = screen != nullptr ? ::GetDeviceCaps(screen, LOGPIXELSY) / 96.0 : 1.0;
  if (screen != nullptr) ::ReleaseDC(nullptr, screen);
  const int room = static_cast<int>((work.bottom - work.top) / scale) - 20;
  Win32Window::Point origin(10, static_cast<unsigned int>(work.top / scale) + 10);
  Win32Window::Size size(440, std::max(420, std::min(780, room)));
  if (!window.Create(L"Hedioum", origin, size)) {
    return EXIT_FAILURE;
  }
  window.SetQuitOnClose(true);

  ::MSG msg;
  while (::GetMessage(&msg, nullptr, 0, 0)) {
    ::TranslateMessage(&msg);
    ::DispatchMessage(&msg);
  }

  ::CoUninitialize();
  return EXIT_SUCCESS;
}
