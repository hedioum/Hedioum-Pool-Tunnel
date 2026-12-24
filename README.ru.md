# Hedioum Pool Tunnel

[![Latest release](https://img.shields.io/github/v/release/hedioum/Hedioum-Pool-Tunnel?color=blue&label=release)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/total?color=brightgreen&label=downloads)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)
[![License: GPL-3.0](https://img.shields.io/github/license/hedioum/Hedioum-Pool-Tunnel?color=blue)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/hedioum/Hedioum-Pool-Tunnel/ci.yml?branch=main&label=CI)](https://github.com/hedioum/Hedioum-Pool-Tunnel/actions/workflows/ci.yml)
[![Stars](https://img.shields.io/github/stars/hedioum/Hedioum-Pool-Tunnel?style=flat)](https://github.com/hedioum/Hedioum-Pool-Tunnel/stargazers)

🌐 **[🇬🇧 English](README.md)** · **[🇮🇷 فارسی](README.fa.md)** · **🇷🇺 Русский** · **[🇨🇳 中文](README.zh.md)** · **[Сайт](https://hedioum.github.io/Hedioum-Pool-Tunnel/)**

Hedioum Pool Tunnel скрывает ваш трафик от цензуры на основе DPI (обход блокировок).
Его зашифрованный туннель выглядит как обычный трафик SSH, HTTPS, почты, баз данных или
панелей хостинга. Он работает тремя способами:

- **Сервер ↔ сервер:** хаб внутри цензурируемой сети туннелирует трафик на зарубежный
  сервер — для пользователей X-UI / SOCKS, TUN-интерфейса, целой LAN (режим шлюза) или
  маршрутизатора MikroTik.
- **Устройство → сервер:** приложения для Android, Windows, macOS и Linux подключают телефон
  или компьютер напрямую к зарубежному серверу. Хаб не нужен.
- **Устройство → ретранслятор → сервер (v0.14+):** ретранслятор (relay) внутри цензурируемой
  сети доставляет трафик приложений на зарубежный сервер, но не может его прочитать.

```text
Сервер ↔ сервер     пользователи ─▶ [ хаб ] ══ скрытый туннель ══▶ [ зарубежный сервер ] ─▶ интернет
                    (X-UI, SOCKS, TUN, вся LAN, MikroTik)
Устройство → сервер [ приложение ]          ══ скрытый туннель ══▶ [ зарубежный сервер ] ─▶ интернет
                    (Android, Windows, macOS, Linux)
Через relay         [ приложение ] ══▶ [ relay, не читает трафик ] ══▶ [ зарубежный сервер ] ─▶ интернет
```

<a id="quick-access"></a>

## 🧭 Быстрый доступ

| Мне нужно… | Для чего |
|---|---|
| 📱 **[Приложения](#download)** · Android · Windows · macOS · Linux | Подключить телефон или компьютер к своему серверу |
| 🖥 **[Сервер](docs/SERVER.ru.md)** · установка одной строкой, CLI, панель | Настроить зарубежный сервер и, при желании, хаб |
| 🔁 **[Ретранслятор](docs/SERVER.ru.md#relays)** · `setup-relay` | Сервер внутри страны между приложениями и зарубежным сервером |
| 📡 **[MikroTik](docs/MIKROTIK.ru.md)** · контейнер RouterOS | Пустить целую LAN через туннель прямо с маршрутизатора |
| 🐳 **[Docker](docs/SERVER.ru.md#docker)** · `ghcr.io/hedioum/pool-tunnel` | Запустить хаб в контейнере |
| 🔧 **[Сборка из исходников](docs/SERVER.ru.md#build)** | Собрать бинарник самому |

<a id="download"></a>

## ⬇️ Скачать

| Платформа | Скачать (с числом загрузок) | Требования |
|---|---|---|
| 🤖 **Android** | [![arm64 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-0.14.0-android-arm64.apk?displayAssetName=false&label=arm64%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-0.14.0-android-arm64.apk) [![armv7 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-0.14.0-android-armv7.apk?displayAssetName=false&label=armv7%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-0.14.0-android-armv7.apk) | Android 9+ (armv7 для старых телефонов) |
| 🪟 **Windows** | [![x64 installer](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-windows-x64-setup.exe?displayAssetName=false&label=x64%20installer&color=0078D4&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-windows-x64-setup.exe) | Windows 10 1809 / 11, x64 |
| 🍎 **macOS** | [![DMG](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/Hedioum-0.14.0.dmg?displayAssetName=false&label=universal%20DMG&logo=apple&color=555555&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/Hedioum-0.14.0.dmg) | macOS 13+, Apple Silicon или Intel |
| 🐧 **Linux amd64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-amd64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-amd64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-amd64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-amd64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-amd64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-amd64.tar.gz) | systemd; Ubuntu, Debian, Fedora, Arch |
| 🐧 **Linux arm64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-arm64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-arm64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-arm64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-arm64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-arm64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-arm64.tar.gz) | systemd; Ubuntu, Debian, Fedora, Arch |
| 🖥 **Сервер** | `bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)` <br> или бинарник: [![amd64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-tunnel?displayAssetName=false&label=amd64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-tunnel) [![arm64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-tunnel-arm64?displayAssetName=false&label=arm64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-tunnel-arm64) [![armv7](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-tunnel-armv7?displayAssetName=false&label=armv7&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-tunnel-armv7) | Linux VPS с systemd, от root |

Старые версии и все файлы: **[все релизы](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)** ·
каждый релиз подписан: **[проверка загрузки](docs/CLIENTS.ru.md#verify)** ·
установка на каждой платформе: **[клиентские приложения](docs/CLIENTS.ru.md#install)**.

<a id="quick-start"></a>

## 🚀 Быстрый старт

1. **Установите сервер** на VPS за пределами цензурируемой сети, от root:

       bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

   Затем в открывшейся настройке выберите **Foreign Egress Node (Target)**.

2. **Получите токен для подключения** (pairing token) на этом сервере:

       sudo hedioum-tunnel pairing-token

3. **Добавьте его в приложении**: вставьте токен (или отсканируйте QR-код из другого
   приложения Hedioum) и нажмите большую кнопку. Сервера ещё нет? Выберите в приложении
   «No server yet? Set one up» — оно само установит и настроит сервер по SSH.

Для туннеля сервер ↔ сервер (хаб, X-UI, режим шлюза) см. **[руководство по серверу](docs/SERVER.ru.md)**.

<a id="features"></a>

## 🌟 Возможности

- **16 маскировок, цельные персоны:** SSH, HTTPS, почта, базы данных и панели хостинга/devops
  (cPanel, WHM, DirectAdmin, Grafana…), собранные в личности, которые узнал бы настоящий
  админ. Неавторизованные зонды попадают на настоящий `sshd`, вход в панель или уникальную
  для установки веб-приманку.
- **Настоящие сертификаты:** с доменом — автопродлеваемый сертификат Let's Encrypt; без
  него — самоподписанный или персона панели DirectAdmin.
- **Современное шифрование:** ChaCha20-Poly1305 с ключом из вашего токена через HKDF. Токен
  никогда не передаётся по сети; привязанная к каналу аутентификация защищает от MITM.
- **Трудно распознать:** плавающие лимиты полосы на каждое соединение, время жизни
  соединений с учётом протокола и свой набор маскировок у каждой установки — двух одинаковых
  серверов нет.
- **Быстро и с самовосстановлением:** пулы Chaos Mesh масштабируются по реальной полосе и
  сливаются без обрывов; многопортовая гонка подключения обходит заблокированный порт; BBR
  включён по умолчанию.
- **Полный TCP + UDP, без утечки DNS:** работают QUIC/HTTP3 и звонки, DNS разрешается на
  зарубежном сервере, IPv6 — по желанию.
- **Слепые ретрансляторы:** поставьте сервер внутри страны между приложениями и зарубежным
  сервером. Каждый поток зашифрован между приложением и зарубежным сервером, поэтому
  ретранслятор не видит ни адреса назначения, ни содержимого. Приложение само выбирает
  маршрут и меняет его, если он перестал работать.
- **Пользователи:** у каждого свой токен с лимитами трафика, устройств и срока; вы решаете,
  какими ретрансляторами он может пользоваться.
- **Целые сети:** TUN-интерфейс, прозрачный режим шлюза, MikroTik/RouterOS и крошечный
  мультиарх-образ Docker.
- **Приложения с kill switch:** Android, Windows, macOS и Linux; подписанные обновления в один
  клик; приложение даже может настроить ваш сервер по SSH, а обновить или перезапустить его —
  через туннель.
- **Просто в работе:** установка одной строкой, подключение вставкой одного токена,
  терминальная панель, самообновление с откатом, проверки speedtest/probe/репутации IP,
  порт 443 вместе с другим сервисом и передача трафика локальному прокси (3x-ui / WARP).

<p>
  <img src="docs/screenshots/android-connected-en.png" height="320" alt="Android: подключено">
  <img src="docs/screenshots/android-server-setup-en.png" height="320" alt="Android: настройка сервера по SSH">
  <img src="docs/screenshots/macos-menubar-en.png" height="320" alt="Строка меню macOS">
  <img src="docs/screenshots/linux-connected-en.png" height="320" alt="Linux: подключено">
</p>

<a id="docs"></a>

## 📚 Документация

| Страница | Что внутри |
|---|---|
| 📱 **[Клиентские приложения](docs/CLIENTS.ru.md)** | Начало работы, установка на каждой платформе, обновления, удаление, если что-то не так, проверка загрузки |
| 🖥 **[Сервер](docs/SERVER.ru.md)** | Установка и обновление (и когда GitHub заблокирован), пользователи, ретрансляторы, неинтерактивная настройка, диагностика, панель, Docker, сборка из исходников |
| 🏗 **[Как это работает](docs/ARCHITECTURE.ru.md)** | Архитектура, топология и все возможности подробно |
| 📡 **[MikroTik](docs/MIKROTIK.ru.md)** | Шлюз для всей LAN в контейнере RouterOS, шаг за шагом |
| 🚀 [Deployment](docs/DEPLOY.md) · [Disguises](docs/MIMICS.md) · [Port 443 / front proxy](docs/FRONT_PROXY.md) · [Local proxy egress](docs/EGRESS_UPSTREAM.md) · [CDN fronting](docs/CDN_FRONTING.md) · [Updates and signing](docs/UPDATES.md) | Подробные руководства (на английском) |

<a id="support"></a>

## ☕ Поддержка

Если проект помог вам сохранить свободный интернет — можно угостить команду кофе (USDT):
- **TRC20:** TRhwZFoHRZ9oux4emFXTj63aib9nuC2J2J
- **BEP20 / ERC20:** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **TON:** UQCqq0wYNDVhq9AXAZ5vOQ2ZgMmP6O0UTgvU1YhNeIpkUp1s

Спасибо за поддержку! 🙏

## 📄 Лицензия

[GPL-3.0](LICENSE).
