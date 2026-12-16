#include "my_application.h"

#include <dlfcn.h>

#include <initializer_list>

#include <flutter_linux/flutter_linux.h>
#ifdef GDK_WINDOWING_X11
#include <gdk/gdkx.h>
#endif

#include "flutter/generated_plugin_registrant.h"

// The tray icon: libayatana-appindicator3 (or the older libappindicator3), loaded
// when the window starts, so the packages only recommend it. Without it, or without a
// tray on the desktop, the window behaves as it always did.
struct Indicator;
struct Tray {
  Indicator* (*create)(const gchar*, const gchar*, int);
  void (*set_status)(Indicator*, int);
  void (*set_menu)(Indicator*, GtkMenu*);
  void (*set_icon)(Indicator*, const gchar*, const gchar*);
  void (*set_theme_path)(Indicator*, const gchar*);
  void (*set_title)(Indicator*, const gchar*);
};
constexpr int kCategoryStatus = 0;  // APP_INDICATOR_CATEGORY_APPLICATION_STATUS
constexpr int kStatusActive = 1;    // APP_INDICATOR_STATUS_ACTIVE

static gboolean load_tray(Tray* t) {
  void* lib = nullptr;
  for (const char* name : {"libayatana-appindicator3.so.1", "libappindicator3.so.1"}) {
    if ((lib = dlopen(name, RTLD_NOW | RTLD_LOCAL)) != nullptr) break;
  }
  if (lib == nullptr) return FALSE;
  t->create = reinterpret_cast<decltype(t->create)>(dlsym(lib, "app_indicator_new"));
  t->set_status = reinterpret_cast<decltype(t->set_status)>(dlsym(lib, "app_indicator_set_status"));
  t->set_menu = reinterpret_cast<decltype(t->set_menu)>(dlsym(lib, "app_indicator_set_menu"));
  t->set_icon = reinterpret_cast<decltype(t->set_icon)>(dlsym(lib, "app_indicator_set_icon_full"));
  t->set_theme_path = reinterpret_cast<decltype(t->set_theme_path)>(dlsym(lib, "app_indicator_set_icon_theme_path"));
  t->set_title = reinterpret_cast<decltype(t->set_title)>(dlsym(lib, "app_indicator_set_title"));
  return t->create && t->set_status && t->set_menu && t->set_icon && t->set_theme_path;
}

// Whether a tray shows status icons now: KDE, or GNOME with the AppIndicator extension
// (on by default on Ubuntu). Only then may closing the window leave it in the tray.
static gboolean tray_host() {
  g_autoptr(GDBusConnection) bus = g_bus_get_sync(G_BUS_TYPE_SESSION, nullptr, nullptr);
  if (bus == nullptr) return FALSE;
  g_autoptr(GVariant) r = g_dbus_connection_call_sync(
      bus, "org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus",
      "NameHasOwner", g_variant_new("(s)", "org.kde.StatusNotifierWatcher"),
      G_VARIANT_TYPE("(b)"), G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  gboolean has = FALSE;
  if (r != nullptr) g_variant_get(r, "(b)", &has);
  return has;
}

struct _MyApplication {
  GtkApplication parent_instance;
  char** dart_entrypoint_arguments;
  FlMethodChannel* channel;
  GtkWindow* window;
  Tray tray;
  gboolean has_tray;      // the library is there
  Indicator* indicator;   // made on the first "tray" call
  GtkWidget* state_item;  // "Connected", not clickable
  GtkWidget* toggle_item;
  GtkWidget* open_item;
  GtkWidget* quit_item;
  gboolean keep;          // closing the window leaves it in the tray
  gboolean start_hidden;  // started at login: only the tray icon
};

G_DEFINE_TYPE(MyApplication, my_application, GTK_TYPE_APPLICATION)

// Called when first Flutter frame received.
static void first_frame_cb(MyApplication* self, FlView* view) {
  if (self->start_hidden) return;
  gtk_widget_show(gtk_widget_get_toplevel(GTK_WIDGET(view)));
}

static void tray_toggle_cb(GtkMenuItem*, gpointer data) {
  MyApplication* self = MY_APPLICATION(data);
  fl_method_channel_invoke_method(self->channel, "tray_toggle", nullptr, nullptr, nullptr, nullptr);
}

static void tray_open_cb(GtkMenuItem*, gpointer data) {
  MyApplication* self = MY_APPLICATION(data);
  self->start_hidden = FALSE;
  gtk_widget_show(GTK_WIDGET(self->window));
  gtk_window_present(self->window);
  fl_method_channel_invoke_method(self->channel, "tray_shown", nullptr, nullptr, nullptr, nullptr);
}

// Ends the window only; the service keeps the tunnel.
static void tray_quit_cb(GtkMenuItem*, gpointer data) {
  g_application_quit(G_APPLICATION(data));
}

static GtkWidget* menu_item(GtkWidget* menu, GCallback cb, MyApplication* self) {
  GtkWidget* item = gtk_menu_item_new_with_label("");
  if (cb != nullptr) {
    g_signal_connect(item, "activate", cb, self);
  } else {
    gtk_widget_set_sensitive(item, FALSE);
  }
  gtk_menu_shell_append(GTK_MENU_SHELL(menu), item);
  gtk_widget_show(item);
  return item;
}

static void make_indicator(MyApplication* self) {
  if (self->indicator != nullptr || !self->has_tray) return;
  self->indicator = self->tray.create(APPLICATION_ID, "hedioum-tray-off", kCategoryStatus);
  if (self->indicator == nullptr) return;
  g_autofree gchar* exe = g_file_read_link("/proc/self/exe", nullptr);
  if (exe != nullptr) {
    g_autofree gchar* dir = g_path_get_dirname(exe);
    g_autofree gchar* icons = g_build_filename(dir, "data", "tray", nullptr);
    self->tray.set_theme_path(self->indicator, icons);
  }
  GtkWidget* menu = gtk_menu_new();
  self->state_item = menu_item(menu, nullptr, self);
  self->toggle_item = menu_item(menu, G_CALLBACK(tray_toggle_cb), self);
  GtkWidget* line = gtk_separator_menu_item_new();
  gtk_widget_show(line);
  gtk_menu_shell_append(GTK_MENU_SHELL(menu), line);
  self->open_item = menu_item(menu, G_CALLBACK(tray_open_cb), self);
  self->quit_item = menu_item(menu, G_CALLBACK(tray_quit_cb), self);
  self->tray.set_menu(self->indicator, GTK_MENU(menu));
  if (self->tray.set_title != nullptr) self->tray.set_title(self->indicator, "Hedioum");
  self->tray.set_status(self->indicator, kStatusActive);
}

static const gchar* text(FlValue* map, const gchar* key) {
  FlValue* v = fl_value_lookup_string(map, key);
  return v != nullptr && fl_value_get_type(v) == FL_VALUE_TYPE_STRING ? fl_value_get_string(v) : "";
}

// "tray" takes {on, state, action, open, quit, keep} and answers whether a tray shows it.
static void tray_call(MyApplication* self, FlMethodCall* call) {
  FlValue* args = fl_method_call_get_args(call);
  gboolean host = self->has_tray && tray_host();
  if (fl_value_get_type(args) == FL_VALUE_TYPE_MAP) {
    FlValue* keep = fl_value_lookup_string(args, "keep");
    self->keep = keep != nullptr && fl_value_get_type(keep) == FL_VALUE_TYPE_BOOL && fl_value_get_bool(keep);
    // Only with a tray to show it: without one the indicator falls back to an icon of
    // its own in this process, which can abort GTK where the icon cannot be loaded (a
    // container, a sandboxed image loader). Made later, once a tray is there.
    if (host) make_indicator(self);
    if (self->indicator != nullptr) {
      FlValue* on = fl_value_lookup_string(args, "on");
      gboolean connected = on != nullptr && fl_value_get_type(on) == FL_VALUE_TYPE_BOOL && fl_value_get_bool(on);
      self->tray.set_icon(self->indicator, connected ? "hedioum-tray-on" : "hedioum-tray-off", text(args, "state"));
      gtk_menu_item_set_label(GTK_MENU_ITEM(self->state_item), text(args, "state"));
      gtk_menu_item_set_label(GTK_MENU_ITEM(self->toggle_item), text(args, "action"));
      gtk_menu_item_set_label(GTK_MENU_ITEM(self->open_item), text(args, "open"));
      gtk_menu_item_set_label(GTK_MENU_ITEM(self->quit_item), text(args, "quit"));
    }
  }
  // Started hidden but nothing to show it from: show the window after all.
  if (self->start_hidden && !host) tray_open_cb(nullptr, self);
  g_autoptr(FlValue) value = fl_value_new_bool(host && self->indicator != nullptr);
  fl_method_call_respond_success(call, value, nullptr);
}

// Closing the window leaves it in the tray while a tray shows the icon.
static gboolean delete_cb(GtkWidget* window, GdkEvent*, gpointer data) {
  MyApplication* self = MY_APPLICATION(data);
  if (!self->keep || self->indicator == nullptr || !tray_host()) return FALSE;
  gtk_widget_hide(window);
  fl_method_channel_invoke_method(self->channel, "tray_hidden", nullptr, nullptr, nullptr, nullptr);
  return TRUE;
}

struct Request {
  GtkFileChooserNative* dialog;
  FlMethodCall* call;
};

// Answers with the chosen path, or with null.
static void file_chosen_cb(GtkNativeDialog* dialog, gint response,
                           gpointer data) {
  Request* r = static_cast<Request*>(data);
  g_autofree gchar* path =
      response == GTK_RESPONSE_ACCEPT
          ? gtk_file_chooser_get_filename(GTK_FILE_CHOOSER(dialog))
          : nullptr;
  g_autoptr(FlValue) value =
      path != nullptr ? fl_value_new_string(path) : fl_value_new_null();
  fl_method_call_respond_success(r->call, value, nullptr);
  g_object_unref(r->call);
  g_object_unref(r->dialog);
  delete r;
}

// "tray" sets the tray icon; "open" takes whether only pictures count, "save" the proposed name; see
// lib/desktop.dart.
static void method_call_cb(FlMethodChannel*, FlMethodCall* call,
                           gpointer data) {
  MyApplication* self = MY_APPLICATION(data);
  const gchar* name = fl_method_call_get_name(call);
  if (g_strcmp0(name, "tray") == 0) {
    tray_call(self, call);
    return;
  }
  FlValue* args = fl_method_call_get_args(call);
  gboolean save = g_strcmp0(name, "save") == 0;
  if (!save && g_strcmp0(name, "open") != 0) {
    fl_method_call_respond_not_implemented(call, nullptr);
    return;
  }
  Request* r = new Request;
  r->call = FL_METHOD_CALL(g_object_ref(call));
  r->dialog = gtk_file_chooser_native_new(
      nullptr, self->window,
      save ? GTK_FILE_CHOOSER_ACTION_SAVE : GTK_FILE_CHOOSER_ACTION_OPEN,
      nullptr, nullptr);
  GtkFileChooser* chooser = GTK_FILE_CHOOSER(r->dialog);
  if (save) {
    gtk_file_chooser_set_do_overwrite_confirmation(chooser, TRUE);
    gtk_file_chooser_set_current_name(chooser, fl_value_get_string(args));
  } else if (fl_value_get_bool(args)) {
    GtkFileFilter* filter = gtk_file_filter_new();
    gtk_file_filter_add_mime_type(filter, "image/png");
    gtk_file_filter_add_mime_type(filter, "image/jpeg");
    gtk_file_filter_add_mime_type(filter, "image/gif");
    gtk_file_chooser_set_filter(chooser, filter);
  }
  gtk_native_dialog_set_modal(GTK_NATIVE_DIALOG(r->dialog), TRUE);
  g_signal_connect(r->dialog, "response", G_CALLBACK(file_chosen_cb), r);
  gtk_native_dialog_show(GTK_NATIVE_DIALOG(r->dialog));
}

// Implements GApplication::activate. A second start shows the window of the first.
static void my_application_activate(GApplication* application) {
  MyApplication* self = MY_APPLICATION(application);
  GtkWindow* old = gtk_application_get_active_window(GTK_APPLICATION(application));
  if (old != nullptr) {
    tray_open_cb(nullptr, self);  // also when it waits in the tray
    return;
  }
  GtkWindow* window =
      GTK_WINDOW(gtk_application_window_new(GTK_APPLICATION(application)));
  self->window = window;
  gtk_window_set_default_icon_name(APPLICATION_ID);
  self->has_tray = load_tray(&self->tray);
  // "--hidden": started at login, so only the tray icon, if a tray shows it.
  for (char** a = self->dart_entrypoint_arguments; a != nullptr && *a != nullptr; a++) {
    if (g_strcmp0(*a, "--hidden") == 0) self->start_hidden = self->has_tray && tray_host();
  }
  g_signal_connect(window, "delete-event", G_CALLBACK(delete_cb), self);

  // A header bar where that is the custom: on GNOME, and on Wayland, where some desktops
  // draw no title bar of their own.
  gboolean use_header_bar = TRUE;
#ifdef GDK_WINDOWING_X11
  GdkScreen* screen = gtk_window_get_screen(window);
  if (GDK_IS_X11_SCREEN(screen)) {
    const gchar* wm_name = gdk_x11_screen_get_window_manager_name(screen);
    if (g_strcmp0(wm_name, "GNOME Shell") != 0) {
      use_header_bar = FALSE;
    }
  }
#endif
  gtk_window_set_title(window, "Hedioum");
  if (use_header_bar) {
    GtkHeaderBar* header_bar = GTK_HEADER_BAR(gtk_header_bar_new());
    gtk_widget_show(GTK_WIDGET(header_bar));
    gtk_header_bar_set_title(header_bar, "Hedioum");
    gtk_header_bar_set_show_close_button(header_bar, TRUE);
    gtk_window_set_titlebar(window, GTK_WIDGET(header_bar));
  }
  // Compact, like a phone held upright; a wider window keeps the page centred (see
  // MaterialApp.builder in lib/main.dart).
  gtk_window_set_default_size(window, 440, 780);
  gtk_widget_set_size_request(GTK_WIDGET(window), 340, 420);

  g_autoptr(FlDartProject) project = fl_dart_project_new();
  fl_dart_project_set_dart_entrypoint_arguments(
      project, self->dart_entrypoint_arguments);

  FlView* view = fl_view_new(project);
  gtk_widget_show(GTK_WIDGET(view));
  gtk_container_add(GTK_CONTAINER(window), GTK_WIDGET(view));

  // Show the window when Flutter renders.
  // Requires the view to be realized so we can start rendering.
  g_signal_connect_swapped(view, "first-frame", G_CALLBACK(first_frame_cb),
                           self);
  gtk_widget_realize(GTK_WIDGET(view));

  fl_register_plugins(FL_PLUGIN_REGISTRY(view));
  g_autoptr(FlStandardMethodCodec) codec = fl_standard_method_codec_new();
  self->channel = fl_method_channel_new(
      fl_engine_get_binary_messenger(fl_view_get_engine(view)), "hedioum",
      FL_METHOD_CODEC(codec));
  fl_method_channel_set_method_call_handler(self->channel, method_call_cb,
                                            self, nullptr);

  gtk_widget_grab_focus(GTK_WIDGET(view));
}

// Implements GApplication::local_command_line.
static gboolean my_application_local_command_line(GApplication* application,
                                                  gchar*** arguments,
                                                  int* exit_status) {
  MyApplication* self = MY_APPLICATION(application);
  // Strip out the first argument as it is the binary name.
  self->dart_entrypoint_arguments = g_strdupv(*arguments + 1);

  g_autoptr(GError) error = nullptr;
  if (!g_application_register(application, nullptr, &error)) {
    g_warning("Failed to register: %s", error->message);
    *exit_status = 1;
    return TRUE;
  }

  g_application_activate(application);
  *exit_status = 0;

  return TRUE;
}

// Implements GObject::dispose.
static void my_application_dispose(GObject* object) {
  MyApplication* self = MY_APPLICATION(object);
  g_clear_pointer(&self->dart_entrypoint_arguments, g_strfreev);
  g_clear_object(&self->channel);
  G_OBJECT_CLASS(my_application_parent_class)->dispose(object);
}

static void my_application_class_init(MyApplicationClass* klass) {
  G_APPLICATION_CLASS(klass)->activate = my_application_activate;
  G_APPLICATION_CLASS(klass)->local_command_line =
      my_application_local_command_line;
  G_OBJECT_CLASS(klass)->dispose = my_application_dispose;
}

static void my_application_init(MyApplication* self) {}

MyApplication* my_application_new() {
  // Set the program name to the application ID, which helps various systems
  // like GTK and desktop environments map this running application to its
  // corresponding .desktop file. This ensures better integration by allowing
  // the application to be recognized beyond its binary name.
  g_set_prgname(APPLICATION_ID);

  return MY_APPLICATION(g_object_new(my_application_get_type(),
                                     "application-id", APPLICATION_ID, "flags",
                                     static_cast<GApplicationFlags>(0), nullptr));
}
