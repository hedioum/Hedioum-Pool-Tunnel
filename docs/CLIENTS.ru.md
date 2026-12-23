🌐 **[🇬🇧 English](CLIENTS.md)** · **[🇮🇷 فارسی](CLIENTS.fa.md)** · **🇷🇺 Русский** · **[🇨🇳 中文](CLIENTS.zh.md)** · **[↩ Назад к README](../README.ru.md)**

# 📱 Клиентские приложения

С версии v0.12.0 у Hedioum есть собственные приложения для Android, macOS, Windows и
Linux. Они подключают весь телефон или компьютер напрямую к вашему **зарубежному**
серверу (foreign), так что не нужны ни хаб в Иране, ни отдельный SOCKS- или VPN-клиент.
Приложения — в **[последнем релизе](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)**.
Интерфейс приложений — на английском и персидском, поэтому ниже названия кнопок даны
по-английски.

<p>
  <img src="screenshots/android-add-server-en.png" width="200" alt="Add server">
  <img src="screenshots/android-server-setup-en.png" width="200" alt="Set up a server">
  <img src="screenshots/android-connected-en.png" width="200" alt="Connected">
  <img src="screenshots/android-speed-test-en.png" width="200" alt="Speed test">
</p>

<a id="getting-started"></a>

## Начало работы

1. **Получите токен для подключения** на зарубежном сервере:

       sudo hedioum-tunnel pairing-token            # add --public-ip IP if the detected address is wrong

   Он есть и в панели: Advanced Settings → «Pairing token for the hub». В сервере v0.11.1
   этой команды ещё нет: сначала выполните `sudo hedioum-tunnel update` или используйте
   старый 32-символьный Auth Token вместе с адресом сервера.
2. **Установите приложение** для своего устройства (ниже).
3. **Добавьте сервер.** Вставьте токен. Или отсканируйте QR-код, который другое
   приложение Hedioum показывает в «Share this server»: камерой на Android; приложения для
   компьютера читают QR-код с картинки. На сервере v0.13 и новее Share создаёт отдельного
   пользователя для того, с кем вы делитесь, чтобы позже его можно было ограничить или удалить
   ([Пользователи](SERVER.ru.md#users)).
4. **Нажмите большую кнопку.** Приложение подключится и будет блокировать интернет всякий
   раз, когда туннель не работает.

**Сервера ещё нет?** Выберите «No server yet? Set one up». Приложение само установит и
настроит сервер по SSH. Нужен свежий сервер Ubuntu или Debian за пределами Ирана с
доступом root, и сервер должен видеть GitHub, чтобы скачать серверную программу и её
подписанный манифест.

| Платформа | Минимальная ОС | Файл | Установка | Kill switch · Трей · Обновления |
|---|---|---|---|---|
| **Android** | Android 9 | `hedioum-X.Y.Z-android-arm64.apk` (`…-armv7.apk` для старых телефонов) | Открыть APK | VPN-сервис · уведомление + плитка быстрых настроек · подписанные; установка через установщик Android |
| **macOS** | macOS 13, Apple Silicon или Intel | `Hedioum-X.Y.Z.dmg` | Перетащить в «Программы» | pf · строка меню · подписанные; проверка раз в день, обновление в один клик (автоматически — по желанию) |
| **Windows** | Windows 10 1809 / 11, x64 | `hedioum-client-X.Y.Z-windows-x64-setup.exe` | Запустить установщик | WFP · трей · подписанные; проверка раз в день, обновление в один клик (автоматически — по желанию) |
| **Linux** | amd64 / arm64 с systemd | `hedioum-client-X.Y.Z-linux-<arch>.deb`, `.rpm` или `.tar.gz` | Менеджер пакетов | nftables · трей (если он есть) · подписанные; проверка раз в день, обновление в один клик (автоматически — по желанию) |

Пока туннель не работает, каждое приложение намеренно блокирует интернет (kill switch).
Чтобы выйти в сеть без туннеля, выключите приложение. Каждое приложение показывает
адрес выхода и его страну, пинг, состояние каждого порта и тест скорости. Скорость и
заметность туннеля выбираете вы (Careful / Balanced / Fast).

<a id="route"></a>

**Маршрут (v0.14).** Если владелец сервера добавил ретрансляторы (relay: серверы внутри
Ирана, которые доводят туннель до сервера, см. [Relays](SERVER.md#relays)), у сервера
больше одного маршрута: Direct (сам сервер) и каждый ретранслятор. Маршрут выбирается в
списке серверов, пункт «Route to this server» (на macOS — кнопка Route рядом с Share и
Users). Auto (рекомендуется) один раз измеряет каждый маршрут, держится за работающий и
переходит к следующему, когда он перестаёт работать, в том числе когда ретранслятор
доступен, а сервер за ним не отвечает. Карточка с цифрами показывает текущий маршрут;
через ретранслятор пинг показывает оба участка: до ретранслятора и до сервера через
него. Обновление и перезапуск собственного сервера всегда идут на сам сервер, никогда
через ретранслятор.

(In English for now:) A relay cannot read what it carries: each stream is sealed between
the app and the server with your own key. With no other route to move to, the app says
"the relay answers, but the server does not answer through it" instead of connected,
and keeps trying.

<a id="install"></a>

## Установка

**Android.** Установите APK `arm64`; если телефон пишет, что он не подходит, — `armv7`.
Разрешите установку из приложения, которым вы открыли файл. Если Play Protect
предупреждает, выберите «Подробнее» → «Всё равно установить». Откройте Hedioum, добавьте
сервер, нажмите большую кнопку и разрешите VPN. На Xiaomi, Huawei, Oppo и Vivo включите
ещё «Автозапуск».

**macOS.** Откройте dmg и перетащите Hedioum в «Программы». Первый запуск будет
заблокирован, так как приложение не зарегистрировано в Apple: откройте «Системные
настройки» → «Конфиденциальность и безопасность» → «Всё равно открыть». Нажмите на щит в
строке меню, затем **Install**, и добавьте сервер.

Если кнопки "Open Anyway" нет или macOS пишет, что приложение повреждено (damaged), выполните в Terminal `xattr -dr com.apple.quarantine /Applications/Hedioum.app` и откройте приложение снова. Это нужно один раз; обновления из самого приложения этого не требуют.

<p><img src="screenshots/macos-menubar-en.png" width="240" alt="Hedioum в строке меню macOS"></p>

**Windows.** Запустите установщик и подтвердите запрос прав администратора. Если
SmartScreen предупреждает, выберите «Подробнее» → «Выполнить в любом случае». Откройте
Hedioum из меню «Пуск» и добавьте сервер.

<p><img src="screenshots/windows-details-en.png" width="240" alt="Hedioum в Windows с подробностями соединения"></p>

**Linux.** Проверено на Ubuntu 22.04, 24.04 и 26.04, Debian 12 и 13, Fedora и Arch.

    sudo apt install ./hedioum-client-X.Y.Z-linux-amd64.deb    # Debian, Ubuntu
    sudo dnf install ./hedioum-client-X.Y.Z-linux-amd64.rpm    # Fedora
    # Others, such as Arch: install nftables and gtk3 first
    tar xzf hedioum-client-X.Y.Z-linux-amd64.tar.gz && cd hedioum-client-X.Y.Z-linux-amd64 && sudo ./install.sh

Затем откройте **Hedioum** из меню приложений. Закрытие окна не разрывает соединение.
Без окна: `hedioum-client help`.

<p><img src="screenshots/linux-connected-en.png" width="240" alt="Hedioum в Linux, подключено"></p>

<a id="updates"></a>

## Обновления

Приложения раз в день проверяют, есть ли новый релиз (в настройках: daily, weekly или
never), и показывают кнопку **Update**. «Update automatically» выключено, пока вы его не
включите. Перед установкой приложение проверяет подпись релиза и SHA-256 файла и никогда
не ставит более старую версию.

- **macOS** обновляет только копию в `/Applications`.
- **Windows** обновляет только копию, установленную установщиком.
- **Android** скачивает и проверяет файл, а вы подтверждаете установку в установщике
  Android.
- **Бета-тестерам Android: удалите приложение один раз.** Ключ релиза сменился, и Android
  не обновит бету поверх. При удалении сохранённые серверы стираются: добавьте их снова.

Одна версия для всего: сервер и все приложения имеют один номер версии и выходят в одном
релизе. Настраивая или обновляя сервер, приложение устанавливает серверную программу
своего же релиза. Если сервер старее или новее приложения, приложение об этом сообщит.

<a id="uninstall"></a>

## Удаление

- **Android:** удалите как любое приложение.
- **macOS:** Settings → «Remove Hedioum…» (или
  `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client uninstall`). Это удаляет
  службу и сохранённые серверы. Затем перетащите Hedioum из «Программ» в Корзину.
- **Windows:** «Параметры» → «Приложения» → Hedioum → «Удалить». Это удаляет службу,
  сетевой драйвер, правила брандмауэра и сохранённые серверы.
- **Linux:** `sudo apt remove hedioum-client` оставляет сохранённые серверы,
  `sudo apt purge hedioum-client` удаляет и их. `sudo dnf remove hedioum-client` удаляет
  их. Для tar.gz выполните `sudo ./uninstall.sh` в распакованной папке (если вы её удалили,
  распакуйте архив снова).
- **Сервер:** `sudo hedioum-tunnel uninstall`.

<a id="troubleshooting"></a>

## Если что-то не так

- **macOS не открывает Hedioum** ("damaged" или нет кнопки "Open Anyway"): выполните в Terminal
  `xattr -dr com.apple.quarantine /Applications/Hedioum.app` и откройте приложение снова.
- **Интернет остался заблокирован** после сбоя или принудительного закрытия:
  - Linux: `sudo hedioum-client repair`
  - macOS: `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client repair`
  - Windows, в терминале, открытом от имени администратора:
    `& "C:\Program Files\Hedioum\hedioum-client.exe" repair`
- **Отчёт для поддержки:** Settings → «Save report» или `hedioum-client diag` (в macOS и Windows — с полным путём, как выше). В отчёте
  нет токенов и ключей.

<a id="verify"></a>

## Проверка загрузки

В каждом релизе есть `SHA256SUMS` и список всех файлов, подписанный minisign
(`hedioum-manifest.json` + `.minisig`). Проверьте подпись ключом проекта, затем сравните
SHA-256 вашего файла с его строкой в списке:

    minisign -V -P RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2 -m hedioum-manifest.json
    sha256sum FILE && grep '"FILE"' hedioum-manifest.json     # macOS: shasum -a 256 FILE

В Windows `Get-FileHash FILE` печатает SHA-256 заглавными буквами; сравнивайте без учёта
регистра. Для Android `apksigner verify --print-certs FILE.apk` показывает сертификат
релиза. Ключ есть и в [packaging/minisign.pub](../packaging/minisign.pub). Приложения
выполняют ту же проверку перед установкой обновления. Подробнее —
**[docs/UPDATES.md](UPDATES.md)**.
