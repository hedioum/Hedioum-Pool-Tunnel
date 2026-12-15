#include "flutter_window.h"

#include <flutter/standard_method_codec.h>
#include <shellapi.h>
#include <shobjidl.h>
#include <windows.h>
#include <windowsx.h>

#include <optional>
#include <string>
#include <thread>
#include <vector>

#include "flutter/generated_plugin_registrant.h"
#include "resource.h"
#include "utils.h"

namespace {

// Posted by the threads that read the tool's output; the channel may only be used
// from the window's own thread.
constexpr UINT kLine = WM_APP + 1;  // wparam: run id, lparam: std::string*
constexpr UINT kDone = WM_APP + 2;  // wparam: run id, lparam: exit code
constexpr UINT kTray = WM_APP + 3;  // the tray icon's events
constexpr UINT kQuit = WM_APP + 4;  // ends the window, after the reply to "quit"
constexpr UINT kTrayId = 1;
constexpr UINT_PTR kHiddenTimer = 1;  // started hidden: show the window if no icon came
enum : UINT { kMenuToggle = 1, kMenuOpen, kMenuQuit };

// The user's own entry that opens the window at login, as the tray icon only.
const wchar_t kRunKey[] = L"Software\\Microsoft\\Windows\\CurrentVersion\\Run";
const wchar_t kRunValue[] = L"Hedioum";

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

std::wstring OwnPath() {
  std::vector<wchar_t> buf(32768);
  DWORD n = GetModuleFileNameW(nullptr, buf.data(),
                               static_cast<DWORD>(buf.size()));
  return std::wstring(buf.data(), n);
}

std::wstring AutostartCommand() { return L"\"" + OwnPath() + L"\" --hidden"; }

bool AutostartOn() {
  DWORD size = 0;
  return RegGetValueW(HKEY_CURRENT_USER, kRunKey, kRunValue, RRF_RT_REG_SZ,
                      nullptr, nullptr, &size) == ERROR_SUCCESS;
}

bool SetAutostart(bool on) {
  if (!on) {
    LSTATUS st = RegDeleteKeyValueW(HKEY_CURRENT_USER, kRunKey, kRunValue);
    return st == ERROR_SUCCESS || st == ERROR_FILE_NOT_FOUND;
  }
  std::wstring cmd = AutostartCommand();
  return RegSetKeyValueW(HKEY_CURRENT_USER, kRunKey, kRunValue, REG_SZ,
                         cmd.c_str(),
                         static_cast<DWORD>((cmd.size() + 1) * sizeof(wchar_t))) ==
         ERROR_SUCCESS;
}

HICON LoadTrayIcon(int id) {
  return static_cast<HICON>(LoadImageW(
      GetModuleHandleW(nullptr), MAKEINTRESOURCEW(id), IMAGE_ICON,
      GetSystemMetrics(SM_CXSMICON), GetSystemMetrics(SM_CYSMICON),
      LR_DEFAULTCOLOR));
}

std::wstring Text(const flutter::EncodableMap& m, const char* key) {
  auto it = m.find(flutter::EncodableValue(key));
  if (it == m.end() || !std::holds_alternative<std::string>(it->second)) {
    return std::wstring();
  }
  return Wide(std::get<std::string>(it->second));
}

bool Flag(const flutter::EncodableMap& m, const char* key) {
  auto it = m.find(flutter::EncodableValue(key));
  return it != m.end() && std::holds_alternative<bool>(it->second) &&
         std::get<bool>(it->second);
}

}  // namespace

UINT FlutterWindow::OpenMessage() {
  static const UINT message = RegisterWindowMessageW(L"HedioumOpenWindow");
  return message;
}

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

  taskbar_created_ = RegisterWindowMessageW(L"TaskbarCreated");
  flutter_controller_->engine()->SetNextFrameCallback([&]() {
    if (!start_hidden_) this->Show();
  });
  if (start_hidden_) SetTimer(GetHandle(), kHiddenTimer, 15000, nullptr);
  flutter_controller_->ForceRedraw();
  return true;
}

void FlutterWindow::OnDestroy() {
  RemoveTray();
  if (icon_on_) DestroyIcon(icon_on_);
  if (icon_off_) DestroyIcon(icon_off_);
  icon_on_ = icon_off_ = nullptr;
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
  if (name == "tray" && args && std::holds_alternative<flutter::EncodableMap>(*args)) {
    result->Success(flutter::EncodableValue(
        TrayCall(std::get<flutter::EncodableMap>(*args))));
    return;
  }
  if (name == "quit") {
    result->Success();
    PostMessage(GetHandle(), kQuit, 0, 0);
    return;
  }
  if (name == "autostart") {
    if (args && std::holds_alternative<bool>(*args)) {
      result->Success(flutter::EncodableValue(SetAutostart(std::get<bool>(*args))));
    } else {
      result->Success(flutter::EncodableValue(AutostartOn()));
    }
    return;
  }
  result->NotImplemented();
}

void FlutterWindow::Invoke(const char* method) {
  if (channel_) channel_->InvokeMethod(method, nullptr);
}

// "tray" takes {on, state, action, open, quit, keep, rtl} and answers whether the icon
// shows.
bool FlutterWindow::TrayCall(const flutter::EncodableMap& args) {
  keep_ = Flag(args, "keep");
  on_ = Flag(args, "on");
  rtl_ = Flag(args, "rtl");
  state_ = Text(args, "state");
  action_ = Text(args, "action");
  open_ = Text(args, "open");
  quit_ = Text(args, "quit");
  if (tray_added_) {
    UpdateTray();
  } else {
    AddTray();
  }
  // Started hidden and no icon yet: at login the taskbar may not be there. It adds the
  // icon once Explorer says "TaskbarCreated"; if none comes, the timer set in OnCreate
  // shows the window.
  return tray_added_;
}

static void FillTip(NOTIFYICONDATAW& nid, const std::wstring& state) {
  std::wstring tip = state.empty() || state == L"Hedioum"
                         ? std::wstring(L"Hedioum")
                         : L"Hedioum \u2014 " + state;
  wcsncpy_s(nid.szTip, _countof(nid.szTip), tip.c_str(), _TRUNCATE);
}

bool FlutterWindow::AddTray() {
  HWND window = GetHandle();
  if (window == nullptr) return false;
  if (icon_on_ == nullptr) icon_on_ = LoadTrayIcon(IDI_TRAY_ON);
  if (icon_off_ == nullptr) icon_off_ = LoadTrayIcon(IDI_TRAY_OFF);
  NOTIFYICONDATAW nid{};
  nid.cbSize = sizeof(nid);
  nid.hWnd = window;
  nid.uID = kTrayId;
  nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP;
  nid.uCallbackMessage = kTray;
  nid.hIcon = on_ ? icon_on_ : icon_off_;
  FillTip(nid, state_);
  if (!Shell_NotifyIconW(NIM_ADD, &nid)) return false;
  nid.uVersion = NOTIFYICON_VERSION_4;
  Shell_NotifyIconW(NIM_SETVERSION, &nid);
  tray_added_ = true;
  tray_window_ = window;
  return true;
}

void FlutterWindow::UpdateTray() {
  NOTIFYICONDATAW nid{};
  nid.cbSize = sizeof(nid);
  nid.hWnd = tray_window_;
  nid.uID = kTrayId;
  nid.uFlags = NIF_ICON | NIF_TIP | NIF_SHOWTIP;
  nid.hIcon = on_ ? icon_on_ : icon_off_;
  FillTip(nid, state_);
  if (!Shell_NotifyIconW(NIM_MODIFY, &nid)) {
    tray_added_ = false;  // Explorer lost it; add it again
    AddTray();
  }
}

void FlutterWindow::RemoveTray() {
  if (!tray_added_) return;
  NOTIFYICONDATAW nid{};
  nid.cbSize = sizeof(nid);
  nid.hWnd = tray_window_;
  nid.uID = kTrayId;
  Shell_NotifyIconW(NIM_DELETE, &nid);
  tray_added_ = false;
}

void FlutterWindow::OpenWindow() {
  start_hidden_ = false;
  HWND window = GetHandle();
  if (window == nullptr) return;
  KillTimer(window, kHiddenTimer);
  ShowWindow(window, IsIconic(window) ? SW_RESTORE : SW_SHOW);
  SetForegroundWindow(window);
  Invoke("tray_shown");
}

// The same menu as on Linux: the state, Connect or Disconnect, then Open and Quit.
void FlutterWindow::TrayMenu(int x, int y) {
  HWND window = GetHandle();
  HMENU menu = CreatePopupMenu();
  if (window == nullptr || menu == nullptr) return;
  AppendMenuW(menu, MF_STRING | MF_GRAYED, 0, state_.c_str());
  AppendMenuW(menu, MF_STRING, kMenuToggle, action_.c_str());
  AppendMenuW(menu, MF_SEPARATOR, 0, nullptr);
  AppendMenuW(menu, MF_STRING, kMenuOpen, open_.c_str());
  AppendMenuW(menu, MF_STRING, kMenuQuit, quit_.c_str());
  SetMenuDefaultItem(menu, kMenuOpen, FALSE);
  // Without this the menu stays open when the user clicks elsewhere.
  SetForegroundWindow(window);
  UINT flags = TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON | TPM_BOTTOMALIGN |
               (GetSystemMetrics(SM_MENUDROPALIGNMENT) ? TPM_RIGHTALIGN : TPM_LEFTALIGN);
  if (rtl_) flags |= TPM_LAYOUTRTL;
  UINT command = static_cast<UINT>(TrackPopupMenuEx(menu, flags, x, y, window, nullptr));
  PostMessage(window, WM_NULL, 0, 0);
  DestroyMenu(menu);
  switch (command) {
    case kMenuToggle:
      Invoke("tray_toggle");
      break;
    case kMenuOpen:
      OpenWindow();
      break;
    case kMenuQuit:
      // Ends the window only; the service keeps the tunnel.
      RemoveTray();
      DestroyWindow(window);
      break;
  }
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
  if (message == OpenMessage()) {
    OpenWindow();
    return 0;
  }
  if (taskbar_created_ != 0 && message == taskbar_created_) {
    tray_added_ = false;  // Explorer started again
    if (!state_.empty()) AddTray();
    return 0;
  }
  switch (message) {
    case kTray:
      switch (LOWORD(lparam)) {
        case NIN_SELECT:
        case NIN_KEYSELECT:
          OpenWindow();
          break;
        case WM_CONTEXTMENU:
          TrayMenu(GET_X_LPARAM(wparam), GET_Y_LPARAM(wparam));
          break;
      }
      return 0;
    case WM_CLOSE:
      // Closing the window leaves it in the tray while the icon shows.
      if (keep_ && tray_added_) {
        ShowWindow(hwnd, SW_HIDE);
        Invoke("tray_hidden");
        return 0;
      }
      break;
    case kQuit:
      RemoveTray();
      DestroyWindow(hwnd);
      return 0;
    case WM_ENDSESSION:
      // Signing out, or an installer closing the window: leave no icon behind.
      if (wparam) {
        RemoveTray();
        DestroyWindow(hwnd);
        return 0;
      }
      break;
    case WM_TIMER:
      if (wparam == kHiddenTimer) {
        KillTimer(hwnd, kHiddenTimer);
        if (start_hidden_ && !tray_added_) OpenWindow();
        return 0;
      }
      break;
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
