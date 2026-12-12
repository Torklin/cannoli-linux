# Прошивка и выбор слота

Оба скрипта работают через **BL2-прелоадер**: юнит при подаче питания слушает USB-серийный
порт и принимает payload, который поднимает fastboot (или выбирает слот). Обработчик —
`firebreak.mediatek.bl2` из `/home/krivoboba/echo/firebreak`.

## Зачем это здесь

Эти два скрипта жили в `/tmp` на ноутбуке и были утеряны при его перезагрузке — вместе с
единственным способом прошить устройство. Восстановлены по рабочему `flash_system_b.py`,
который сохранился в `work/`. Больше в `/tmp` их держать нельзя.

## sb-boot (одноразовый выбор слота B)

```sh
python3 tools/flash/select_b.py
```

Загружает `~/uboot-out/select-b.img`, затем `fastboot reboot`. Нужен после **каждой** потери
питания: загрузчик всегда стартует со слота A (сток), а `fastboot set_active b` на этом
юните отвечает OKAY и ничего не делает.

## Прошивка system_b

```sh
python3 tools/flash/flash_system_b.py /home/krivoboba/alpine/rootfs-voice.squashfs /tmp/flash.log
```

Порядок: погасить питание → Enter → подключить питание → загрузка `access.img` → fastboot →
`flash system_b` (кусками по 4 МиБ, иначе срабатывает watchdog) → `reboot`.

## Что важно

* **`/tmp` не место для этих файлов.** Ноутбук перезагружается — и способ прошить устройство
  исчезает. Держать их только здесь.
* Образы, которые нужны скриптам, лежат вне репозитория:
  `~/echo/cannoli-os-builder/work/bundle/access.img`, `~/uboot-out/select-b.img`.
* `boot_a`/`boot_b` не трогать: на этой конфигурации (`cannoli-pvt-aluminum`) в них нет
  ramdisk, и юнит уходит в цикл перезагрузки. Только `system_b` — см. `docs/flashing.md`.
