#include "flutter_window.h"

#include <flutter/standard_method_codec.h>
#include <shobjidl.h>
#include <windows.h>

#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "flutter/generated_plugin_registrant.h"
#include "utils.h"

namespace {

// Posted by the threads that read the tool's output; the channel may only be used
// from the window's own thread.
constexpr UINT kLine = WM_APP + 1;  // wparam: run id, lparam: std::string*
constexpr UINT kDone = WM_APP + 2;  // wparam: run id, lparam: exit code

std::wstring Wide(const std::string& s) {
  if (s.empty()) return std::wstring();
  int n = MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()),
                              nullptr, 0);
  std::wstring out(n, L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()),
                      out.data(), n);
  return out;
}

// The command line tool, next to this program. Never a path from Dart.
std::wstring ToolPath() {
  std::vector<wchar_t> buf(32768);
  DWORD n = GetModuleFileNameW(nullptr, buf.data(),
                               static_cast<DWORD>(buf.size()));
  std::wstring p(buf.data(), n);
  return p.substr(0, p.find_last_of(L'\\') + 1) + L"hedioum-client.exe";
}

bool PlainCommand(const std::string& c) {
  if (c.empty() || c.size() > 32) return false;
  for (char ch : c) {
    if (!(ch >= 'a' && ch <= 'z') && ch != '-') return false;
  }
  return true;
}

// Asks the user for a file; nullopt when they cancel.
std::optional<std::string> ChooseFile(HWND owner, bool save, bool pictures,
                                      const std::wstring& name) {
  IFileDialog* dialog = nullptr;
  HRESULT hr = CoCreateInstance(
      save ? CLSID_FileSaveDialog : CLSID_FileOpenDialog, nullptr,
      CLSCTX_INPROC_SERVER,
      save ? IID_IFileSaveDialog : IID_IFileOpenDialog,
      reinterpret_cast<void**>(&dialog));
  if (FAILED(hr)) return std::nullopt;
  DWORD options = 0;
  dialog->GetOptions(&options);
  dialog->SetOptions(options | FOS_FORCEFILESYSTEM |
                     (save ? FOS_OVERWRITEPROMPT : FOS_FILEMUSTEXIST));
  if (save) {
    dialog->SetFileName(name.c_str());
  } else if (pictures) {
    COMDLG_FILTERSPEC types[] = {{L"Pictures", L"*.png;*.jpg;*.jpeg;*.gif"}};
    dialog->SetFileTypes(1, types);
  }
  std::optional<std::string> out;
  if (SUCCEEDED(dialog->Show(owner))) {
    IShellItem* item = nullptr;
    if (SUCCEEDED(dialog->GetResult(&item))) {
      PWSTR path = nullptr;
      if (SUCCEEDED(item->GetDisplayName(SIGDN_FILESYSPATH, &path))) {
        out = Utf8FromUtf16(path);
        CoTaskMemFree(path);
      }
      item->Release();
    }
  }
  dialog->Release();
  return out;
}

}  // namespace

FlutterWindow::FlutterWindow(const flutter::DartProject& project)
    : project_(project) {}

FlutterWindow::~FlutterWindow() {}

bool FlutterWindow::OnCreate() {
  if (!Win32Window::OnCreate()) {
    return false;
  }

  RECT frame = GetClientArea();
  flutter_controller_ = std::make_unique<flutter::FlutterViewController>(
      frame.right - frame.left, frame.bottom - frame.top, project_);
  if (!flutter_controller_->engine() || !flutter_controller_->view()) {
    return false;
  }
  RegisterPlugins(flutter_controller_->engine());
  channel_ = std::make_unique<flutter::MethodChannel<flutter::EncodableValue>>(
      flutter_controller_->engine()->messenger(), "hedioum",
      &flutter::StandardMethodCodec::GetInstance());
  channel_->SetMethodCallHandler([this](const auto& call, auto result) {
    HandleCall(call, std::move(result));
  });
  SetChildContent(flutter_controller_->view()->GetNativeWindow());

  flutter_controller_->engine()->SetNextFrameCallback([&]() {
    this->Show();
  });
  flutter_controller_->ForceRedraw();
  return true;
}

void FlutterWindow::OnDestroy() {
  channel_ = nullptr;
  runs_.clear();
  if (flutter_controller_) {
    flutter_controller_ = nullptr;
  }
  Win32Window::OnDestroy();
}

// "open" takes whether only pictures count, "save" the proposed name, "run" the id, the
// command and the input of a run of the tool; see lib/desktop.dart.
void FlutterWindow::HandleCall(
    const flutter::MethodCall<flutter::EncodableValue>& call, Result result) {
  const std::string& name = call.method_name();
  const auto* args = call.arguments();
  if (name == "open" || name == "save") {
    bool save = name == "save";
    bool pictures = false;
    std::wstring file;
    if (save && args && std::holds_alternative<std::string>(*args)) {
      file = Wide(std::get<std::string>(*args));
    } else if (!save && args && std::holds_alternative<bool>(*args)) {
      pictures = std::get<bool>(*args);
    }
    auto path = ChooseFile(GetHandle(), save, pictures, file);
    if (path) {
      result->Success(flutter::EncodableValue(*path));
    } else {
      result->Success();
    }
    return;
  }
  if (name == "run" && args && std::holds_alternative<flutter::EncodableMap>(*args)) {
    Run(std::get<flutter::EncodableMap>(*args), std::move(result));
    return;
  }
  result->NotImplemented();
}

// Run starts the tool without a console window; its lines and its end come back as
// messages to this window.
void FlutterWindow::Run(const flutter::EncodableMap& args, Result result) {
  auto id_it = args.find(flutter::EncodableValue("id"));
  auto command_it = args.find(flutter::EncodableValue("command"));
  auto input_it = args.find(flutter::EncodableValue("input"));
  if (id_it == args.end() || command_it == args.end() ||
      input_it == args.end() ||
      !std::holds_alternative<int32_t>(id_it->second) ||
      !std::holds_alternative<std::string>(command_it->second) ||
      !std::holds_alternative<std::vector<uint8_t>>(input_it->second) ||
      !PlainCommand(std::get<std::string>(command_it->second))) {
    result->Error("bad-run", "bad arguments");
    return;
  }
  int id = std::get<int32_t>(id_it->second);
  std::wstring command = Wide(std::get<std::string>(command_it->second));
  std::vector<uint8_t> input = std::get<std::vector<uint8_t>>(input_it->second);

  SECURITY_ATTRIBUTES sa{sizeof(sa), nullptr, TRUE};
  HANDLE in_read, in_write, out_read, out_write;
  if (!CreatePipe(&in_read, &in_write, &sa, 0)) {
    result->Error("run", "pipe");
    return;
  }
  if (!CreatePipe(&out_read, &out_write, &sa, 0)) {
    CloseHandle(in_read);
    CloseHandle(in_write);
    result->Error("run", "pipe");
    return;
  }
  SetHandleInformation(in_write, HANDLE_FLAG_INHERIT, 0);
  SetHandleInformation(out_read, HANDLE_FLAG_INHERIT, 0);
  HANDLE nul = CreateFileW(L"NUL", GENERIC_WRITE, FILE_SHARE_WRITE, &sa,
                           OPEN_EXISTING, 0, nullptr);

  // The child inherits these three handles and no other: a run that held another
  // run's pipe open would keep that one from ending.
  HANDLE inherit[] = {in_read, out_write, nul};
  SIZE_T size = 0;
  InitializeProcThreadAttributeList(nullptr, 1, 0, &size);
  std::vector<uint8_t> list_buf(size);
  auto list = reinterpret_cast<LPPROC_THREAD_ATTRIBUTE_LIST>(list_buf.data());
  bool started = false;
  PROCESS_INFORMATION pi{};
  if (nul != INVALID_HANDLE_VALUE &&
      InitializeProcThreadAttributeList(list, 1, 0, &size) &&
      UpdateProcThreadAttribute(list, 0, PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
                                inherit, sizeof(inherit), nullptr, nullptr)) {
    STARTUPINFOEXW si{};
    si.StartupInfo.cb = sizeof(si);
    si.StartupInfo.dwFlags = STARTF_USESTDHANDLES;
    si.StartupInfo.hStdInput = in_read;
    si.StartupInfo.hStdOutput = out_write;
    si.StartupInfo.hStdError = nul;
    si.lpAttributeList = list;
    std::wstring tool = ToolPath();
    std::wstring line = L"\"" + tool + L"\" " + command;
    started = CreateProcessW(tool.c_str(), line.data(), nullptr, nullptr, TRUE,
                             CREATE_NO_WINDOW | EXTENDED_STARTUPINFO_PRESENT,
                             nullptr, nullptr, &si.StartupInfo, &pi);
    DeleteProcThreadAttributeList(list);
  }
  CloseHandle(in_read);
  CloseHandle(out_write);
  if (nul != INVALID_HANDLE_VALUE) CloseHandle(nul);
  if (!started) {
    CloseHandle(in_write);
    CloseHandle(out_read);
    result->Error("run", "the program could not start");
    return;
  }
  CloseHandle(pi.hThread);
  runs_[id] = std::move(result);

  HWND window = GetHandle();
  HANDLE process = pi.hProcess;
  std::thread([window, id, in_write, out_read, process, input]() {
    const uint8_t* p = input.data();
    size_t left = input.size();
    while (left > 0) {
      DWORD written = 0;
      if (!WriteFile(in_write, p, static_cast<DWORD>(left), &written, nullptr) ||
          written == 0) {
        break;
      }
      p += written;
      left -= written;
    }
    CloseHandle(in_write);
    auto post = [window, id](std::string line) {
      if (!line.empty() && line.back() == '\r') line.pop_back();
      auto* text = new std::string(std::move(line));
      if (!PostMessage(window, kLine, static_cast<WPARAM>(id),
                       reinterpret_cast<LPARAM>(text))) {
        delete text;
      }
    };
    std::string buf;
    char chunk[4096];
    DWORD n = 0;
    while (ReadFile(out_read, chunk, sizeof(chunk), &n, nullptr) && n > 0) {
      buf.append(chunk, n);
      for (size_t at; (at = buf.find('\n')) != std::string::npos;) {
        post(buf.substr(0, at));
        buf.erase(0, at + 1);
      }
    }
    if (!buf.empty()) post(buf);
    CloseHandle(out_read);
    WaitForSingleObject(process, INFINITE);
    DWORD code = 1;
    GetExitCodeProcess(process, &code);
    CloseHandle(process);
    PostMessage(window, kDone, static_cast<WPARAM>(id),
                static_cast<LPARAM>(code));
  }).detach();
}

LRESULT
FlutterWindow::MessageHandler(HWND hwnd, UINT const message,
                              WPARAM const wparam,
                              LPARAM const lparam) noexcept {
  switch (message) {
    case kLine: {
      std::unique_ptr<std::string> text(reinterpret_cast<std::string*>(lparam));
      if (channel_) {
        channel_->InvokeMethod(
            "line", std::make_unique<flutter::EncodableValue>(
                        flutter::EncodableMap{
                            {flutter::EncodableValue("id"),
                             flutter::EncodableValue(static_cast<int32_t>(wparam))},
                            {flutter::EncodableValue("line"),
                             flutter::EncodableValue(*text)}}));
      }
      return 0;
    }
    case kDone: {
      auto it = runs_.find(static_cast<int>(wparam));
      if (it != runs_.end()) {
        it->second->Success(
            flutter::EncodableValue(static_cast<int32_t>(lparam)));
        runs_.erase(it);
      }
      return 0;
    }
    case WM_GETMINMAXINFO: {
      // Small enough for a corner of the screen, large enough for every page.
      double scale = GetDpiForWindow(hwnd) / 96.0;
      auto* info = reinterpret_cast<MINMAXINFO*>(lparam);
      info->ptMinTrackSize.x = static_cast<LONG>(340 * scale);
      info->ptMinTrackSize.y = static_cast<LONG>(420 * scale);
      return 0;
    }
  }

  if (flutter_controller_) {
    std::optional<LRESULT> result =
        flutter_controller_->HandleTopLevelWindowProc(hwnd, message, wparam,
                                                      lparam);
    if (result) {
      return *result;
    }
  }

  switch (message) {
    case WM_FONTCHANGE:
      flutter_controller_->engine()->ReloadSystemFonts();
      break;
  }

  return Win32Window::MessageHandler(hwnd, message, wparam, lparam);
}
