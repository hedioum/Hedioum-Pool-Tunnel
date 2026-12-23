🌐 **[🇬🇧 English](SERVER.md)** · **[🇮🇷 فارسی](SERVER.fa.md)** · **🇷🇺 Русский** · **[🇨🇳 中文](SERVER.zh.md)** · **[↩ Назад к README](../README.ru.md)**

# 🖥 Сервер: установка, управление, Docker

<a id="install"></a>

## 🚀 Установка и обновление

Бинарник самодостаточен: он сам устанавливает свой сервис systemd, открывает файрвол и управляет конфигом — поэтому `install.sh` лишь тонкий загрузчик (определить архитектуру → скачать → запустить бинарник).

Сначала установите **зарубежный (выходной) узел**, чтобы получить токен для внутреннего узла. Полное руководство — **[docs/DEPLOY.md](DEPLOY.md)**.

### Установка одной строкой (если GitHub доступен)
На каждом VPS от root (сначала зарубежный):

    bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

### Вручную (GitHub заблокирован)
Скопируйте подходящий бинарник (`hedioum-tunnel` / `hedioum-tunnel-arm64`) на сервер, затем:

    chmod +x hedioum-tunnel && ./hedioum-tunnel install && hedioum-tunnel

### Неинтерактивно (автоматизация)

    hedioum-tunnel install
    hedioum-tunnel setup-foreign --persona auto --move-ssh --domain vpn.example.com   # зарубежный; печатает pairing-токен
    hedioum-tunnel setup-iran   --alias DE-01 --token <PAIRING_TOKEN> --socks-port 40001   # вставьте токен; добавьте --tun --dns для TUN-интерфейса
    systemctl start hedioum.service

`--persona auto|cpanel|directadmin|devops` выбирает цельную личность (SSH + 9 масок); `--mimics all` (или список через запятую) тоже работает для явного набора. `setup-foreign` печатает самодостаточный **pairing-токен** — вставьте его в `setup-iran`, и IP выхода, порты и персона настроятся сами (без `--target-ip`/`--mimics`). `--domain` опционален (настоящий сертификат Let's Encrypt). На хабе добавьте `--tun` (и `--dns`), чтобы предоставить TUN-интерфейс + резолвер `:53` без утечек. Обновления безопасны и с автоматическим откатом (`hedioum-tunnel update` или `update --file <path>`, когда GitHub заблокирован).

**Редактирование узла на месте** (меняются только переданные флаги; токен сохраняется, если нет `--token`/`--rotate-token`):

    hedioum-tunnel edit-foreign --tls-port 2087 --decoy-style directadmin   # на зарубежном
    hedioum-tunnel edit-node --alias DE-01 --bw 12                          # на внутреннем хабе

### Диагностика

    hedioum-tunnel probe     --node DE-01       # доступность каждой маскировки (хаб)
    hedioum-tunnel speedtest --node DE-01       # реальная пропускная способность выхода (хаб)
    hedioum-tunnel check-ip                     # репутация выходного IP: CLEAN / LIKELY-FLAGGED (зарубежный; на хабе — через туннель узла --node)

<a id="users"></a>

## 👥 Пользователи (зарубежный сервер, v0.13+)

Дайте каждому человеку собственный ключ вместо токена сервера. Токен пользователя работает во
всех приложениях Hedioum, не меняет внешний вид сервера, и его можно ограничить или удалить
отдельно.

    sudo hedioum-tunnel users add ali --quota 50G --days 30 --devices 2   # печатает токен и QR-код ali
    sudo hedioum-tunnel users                                             # список: состояние, трафик, лимиты
    sudo hedioum-tunnel users show ali                                    # снова токен и QR-код
    sudo hedioum-tunnel users set ali --quota 100G --expires 2027-03-01   # изменить лимиты (--disable / --enable)
    sudo hedioum-tunnel users reset-usage ali                             # считать трафик с нуля
    sudo hedioum-tunnel users reset-key ali                               # новый токен; старый перестаёт работать
    sudo hedioum-tunnel users remove ali                                  # токен сразу перестаёт работать

- **Лимиты:** `--quota` считает оба направления вместе (`500M`, `50G`, `none`); `--days` или
  `--expires ПОСЛЕДНИЙ-ДЕНЬ` задаёт срок; `--devices` ограничивает число устройств, одновременно
  использующих пользователя. Приложения v0.13 и новее называют своё устройство, поэтому два
  телефона за одним адресом (релей, домашний роутер) — два устройства, а один телефон в Wi-Fi и
  мобильной сети — одно. Старые приложения считаются по адресу (/24 или /64). Устройство,
  молчащее минуту, перестаёт учитываться.
- Пользователь сверх лимита всё равно подключается, и приложения v0.13 и новее объясняют причину
  («трафик исчерпан», «срок истёк», «слишком много устройств»); старые приложения показывают
  «сервер не отвечает». Удалённый пользователь для сервера — посторонний.
- Работающий сервер подхватывает изменения за несколько секунд, без перезапуска. Пользователи
  и их трафик хранятся в `/etc/hedioum/users/` (в Docker — тоже внутри тома).
- **Share this server** в приложениях на сервере v0.13+ создаёт нового пользователя, поэтому
  собственный токен сервера никогда не покидает устройство владельца. Новый пользователь
  называется `share-MMDD-xxxx`; ограничьте его через `users set`. Для Share сервер должен быть
  доступен с устройства владельца. Share может отдать и **ваш собственный токен** (полный доступ:
  без лимитов и с управлением пользователями) — тому, кто ведёт сервер вместе с вами.
- **Пользователи этого сервера** в приложениях (v0.13+) показывает, добавляет, ограничивает,
  отключает и удаляет пользователей и показывает токен пользователя текстом и QR-кодом.
- Хабы (сервер-сервер) по-прежнему используют собственный токен сервера.
- **Делились до v0.13?** Тот, кто получил сервер через Share в старом приложении, держит
  собственный токен сервера: подключается без лимитов и может управлять пользователями. Если вы
  ему не доверяете, смените токен (`edit-foreign --rotate-token`): вместе с ним меняется внешний
  вид сервера, а хабам и вашим приложениям нужен новый токен.

<a id="relays"></a>

## 🔁 Relays (v0.14+)

This section is in English for now: see [Relays in SERVER.md](SERVER.md#relays). In short: a
relay is a box (usually inside Iran) that carries the apps' pipes to the foreign. It is
blind: every stream through it is sealed between the app and the foreign with the user's
own key, which the relay never has. The owner chooses which relays each user may use
(`users set NAME --relays a,b|all|none`).

<a id="dashboard"></a>

## ⚙️ Панель управления

В любой момент запустите интерактивную панель из терминала:

    hedioum-tunnel

**Возможности панели:**
- Просмотр активных выходных пулов, эндпоинтов каждого узла (маска → цель) и живой динамики обхода DPI (лимиты и джиттер).
- Живые логи демона: события Scale-Up/Down и расход полосы.
- Динамическое добавление, **редактирование** и удаление зарубежных узлов (при редактировании каждое поле заполнено текущим значением — Enter оставляет его) и **редактирование конфигурации зарубежного узла** на месте.
- Запуск **Speedtest**, **Probe** (доступность каждой маски) и **check-ip** (репутация выходного IP) прямо из меню.
- Безопасное самообновление (последний релиз с GitHub).
- Полное удаление и очистка демона.

<a id="docker"></a>

## 🐳 Docker и MikroTik

Hedioum поставляется как крошечный мультиарх (`amd64/arm64/armv7`) образ `FROM scratch`
(~17 МБ) на `ghcr.io/hedioum/pool-tunnel`. Запуск хаба в контейнере:

    docker run -d --name hedioum --restart unless-stopped \
      --cap-add NET_ADMIN --device /dev/net/tun \
      -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest

(Для режима только-SOCKS не нужны ни cap, ни device.) Сначала запишите конфиг разовым
запуском, напр. `docker run --rm -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest
setup-iran --alias FR --token <PAIRING_TOKEN> --socks-port 40001 --tun --dns`. В образе нет
shell, но любую подкоманду можно выполнить через `docker exec hedioum hedioum-tunnel test
--node FR` (speedtest, probe, edit-node, …); после правки конфига `docker restart hedioum`.

**На MikroTik/RouterOS** тот же образ работает в контейнере RouterOS — с работающими TUN и
**режимом шлюза**. Включите `--gateway`, затем на маршрутизаторе просто `mark` трафик и
`route` его на veth-IP контейнера, чтобы пустить **целую LAN** через туннель (без изменений на
устройствах). Полное пошаговое руководство с нуля: **[docs/MIKROTIK.ru.md](MIKROTIK.ru.md)**.

<a id="build"></a>

## 🛠 Сборка из исходников

Если хотите собрать статический бинарник вручную:

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make all        # linux amd64 + arm64
