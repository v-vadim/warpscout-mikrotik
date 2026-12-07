# warpscout-mikrotik

Контейнер ARM64 для MikroTik: сканирование конечных точек Cloudflare WARP и генерация WG/AWG `.conf`.

В образ входят оба сканера:

- [vernette/warpscout](https://github.com/vernette/warpscout) — оригинальный warpscout.
- [niklzz/warpscout-tg](https://github.com/niklzz/warpscout-tg) — форк с проверкой доступности Telegram.

Контейнер поддерживает автоматическое сканирование через Envs и ручную работу в shell.

## Скачать контейнер

Откройте [Releases](https://github.com/v-vadim/warpscout-mikrotik/releases), скачайте `warpscout-mikrotik-arm64.tar` и загрузите файл на MikroTik.
Файл `SHA256SUMS` содержит контрольную сумму контейнера.

## Настройки

Envs, list=`warpscout`:

| Key | Пример Value |
|---|---|
| RUN_MODE | `auto` или `manual` |
| SCAN_COMMAND | `scan -p awg -tg-only -exclude-node DME -conf warp.conf` |
| INTERVAL_SECONDS | `21600` |
| EXTRA_CONFIG_COUNT | `2` |

Для переключения существующего ключа `RUN_MODE`:

```routeros
# Автоматический режим
/container/envs/set [find where list="warpscout" and key="RUN_MODE"] value="auto"

# Ручной режим
/container/envs/set [find where list="warpscout" and key="RUN_MODE"] value="manual"
```

Если ключ `RUN_MODE` ещё не создан, добавьте его с нужным значением:

```routeros
/container/envs/add list=warpscout key=RUN_MODE value="auto"
```

Для ручного режима укажите `value="manual"`. Изменения Envs применяются при следующем запуске контейнера.

### Автоматический режим

Установите `RUN_MODE=auto` или оставьте этот ключ незаданным.

Обязательные ключи:

- `SCAN_COMMAND` — команда сканирования.
- `INTERVAL_SECONDS` — пауза между циклами в секундах. `21600` — 6 часов после завершения сканирования; `0` — один цикл и выход из контейнера.

Сканер выбирается по команде:

| SCAN_COMMAND | Сканер |
|---|---|
| `scan … -tg …` или `scan … -tg-only …` | `warpscout-tg` |
| `scan …` без TG-флагов | `warpscout` |
| `warpscout scan …` | Явно оригинальный warpscout |
| `warpscout-tg scan …` | Явно Telegram-форк |

Явное имя сканера имеет приоритет. Используйте параметры, которые поддерживает выбранный сканер.

Пример с проверкой Telegram и устойчивости туннеля:

```text
scan -p awg -tg-only -P -tun-ping-count 20 -n 20 -jt 3 -t 3 -exclude-node DME -conf warp.conf
```

Пример с оригинальным warpscout:

```text
warpscout scan -p awg -P -exclude-node DME -conf warp.conf
```

В `-conf` укажите только имя файла без каталога. Готовый конфиг сохраняется в `/output`.

### Дополнительные конфиги

`EXTRA_CONFIG_COUNT` задаёт число дополнительных конфигов. Без ключа или при `0` создаётся только основной файл.

При `-conf warp.conf` и `EXTRA_CONFIG_COUNT=2` создаются:

```text
warp.conf
warp-1.conf
warp-2.conf
```

Основной конфиг создаёт warpscout. Дополнительные используют следующие результаты того же сканирования в порядке warpscout, без повторения IP основного и других дополнительных конфигов. Все параметры основного конфига сохраняются; меняется только `Endpoint`.

Дополнительные файлы поддерживаются для обычных WG/AWG `.conf` с одним пиром. Проверки Telegram или скорости не обязательны.

Если подходящих IP меньше, создаётся доступное количество и сообщение в логе. Лишние дополнительные файлы, ранее созданные контейнером для этого имени, удаляются после успешного сканирования. При ошибке скана прежние конфиги сохраняются.

### Ручной режим

Установите `RUN_MODE=manual`. Контейнер будет ожидать ручных команд. `SCAN_COMMAND`, `INTERVAL_SECONDS` и `EXTRA_CONFIG_COUNT` в этом режиме не используются и не обязательны.

Откройте shell контейнера:

```routeros
/container/shell [find where name="warpscout"]
```

Рабочий каталог — `/state`. Для создания аккаунта:

```sh
warpscout register
```

Сканирование оригинальным warpscout:

```sh
warpscout scan -p awg -P -exclude-node DME -conf /output/manual.conf
```

Сканирование Telegram-форком:

```sh
warpscout-tg scan -p awg -tg-only -P -exclude-node DME -conf /output/manual-tg.conf
```

Подбор параметров AWG:

```sh
warpscout-tg find-junk -gen-i1 random
```

Справка по командам:

```sh
warpscout scan -h
warpscout-tg scan -h
warpscout-tg find-junk -h
```

Ручные команды сохраняют файлы по указанным в них путям. Автоматическое создание дополнительных конфигов выполняется только в режиме `auto`.

## Каталоги и аккаунт

Mounts, list=`warpscout`:

| src: каталог на роутере, пример | dst: фиксированный каталог контейнера |
|---|---|
| `/usb1/docker_configs/mihomo_mikrotik/awg` | `/output` |
| `/usb1/docker_configs/warpscout/state` | `/state` |

Оба сканера используют файл `/state/warpscout-account.json`.

Можно заранее положить свой `warpscout-account.json` в каталог на роутере, смонтированный в `/state`. Существующий файл используется без перерегистрации.

В автоматическом режиме отсутствующий аккаунт создаётся выбранным сканером. Если удалить файл, он будет создан при следующем цикле сканирования.

В автоматическом режиме основной конфиг публикуется только при успешном непустом результате. После публикации конфигов записывается `/state/last-success`: UTC-время и уникальный токен. Маркер не содержит ключей.

## Сборка

На Ubuntu x86_64 с Podman:

```sh
sh build-podman.sh
```

С Docker Desktop:

```sh
docker buildx build --platform linux/arm64 --load -t warpscout-mikrotik:arm64 .
docker save --output warpscout-mikrotik-arm64.tar warpscout-mikrotik:arm64
```

## MikroTik

Нужны RouterOS с поддержкой контейнеров, ARM64 и внешний накопитель.

Примеры подготовлены под RouterOS 7.24.5. Сканер должен иметь прямой выход в WAN; не направляйте его трафик через уже работающий WARP.

Пример автоматического режима для существующего `Bridge-Docker` со шлюзом `192.168.254.1/24`:

```routeros
/interface/veth/add name=WARPSCOUT address=192.168.254.31/24 gateway=192.168.254.1 dhcp=no
/interface/bridge/port/add bridge=Bridge-Docker interface=WARPSCOUT
/container/mounts/add list=warpscout src=/usb1/docker_configs/mihomo_mikrotik/awg dst=/output
/container/mounts/add list=warpscout src=/usb1/docker_configs/warpscout/state dst=/state
/container/envs/add list=warpscout key=RUN_MODE value="auto"
/container/envs/add list=warpscout key=SCAN_COMMAND value="scan -p awg -tg-only -exclude-node DME -conf warp.conf"
/container/envs/add list=warpscout key=INTERVAL_SECONDS value="21600"
/container/envs/add list=warpscout key=EXTRA_CONFIG_COUNT value="2"
/container/add name=warpscout file=usb1/warpscout-mikrotik-arm64.tar interface=WARPSCOUT dns=1.1.1.1,8.8.8.8 envlists=warpscout mountlists=warpscout root-dir=/usb1/docker/warpscout logging=yes start-on-boot=no workdir=/state
```

## Лицензия и upstream

Обёртка и скрипты этого репозитория — MIT, см. LICENSE.

Исходники обоих сканеров скачиваются при сборке. Авторство и условия лицензии указаны в проектах:

- [vernette/warpscout](https://github.com/vernette/warpscout)
- [niklzz/warpscout-tg](https://github.com/niklzz/warpscout-tg)

