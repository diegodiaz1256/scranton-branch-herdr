# Plan: Scranton Branch en el móvil

Estado: decidido usar la app oficial, con puente (2026-12-14). Hecho: los
agentes no alcanzan `hc`. Falta la prueba de la fase 1.

## El problema

Hay dos productos con el nombre herdr, y no comparten agentes:

| | Motor | Dónde se ve |
|---|---|---|
| herdr TUI 0.9.5 | su propio servidor | la terminal; aquí vive nuestro plugin |
| Herdr Mobile y Desktop | `herdr-core` (`hc`) | la app de iPhone y Android |

Si instalas la app y la conectas a este PC, saldrá vacía. `hc` acepta como
agente cualquier programa que informe de su estado (OSC 7501), y
`herdr agent attach <agente>` da la terminal de un agente del TUI. Juntando
ambas cosas se puede hacer un puente sin mover los agentes de sitio.

## Qué se verá

La app ordena su bandeja por urgencia: te necesita, terminado, trabajando y
libre. El puente rellena esa bandeja con la oficina:

| En la oficina | En la app |
|---|---|
| Un agente pide permiso o te pregunta | **Te necesita**, con la pregunta |
| `god` acaba lo que le pediste | **Terminado**, con su última línea |
| Un agente trabaja | **Trabajando**, con la tarea o herramienta actual |
| Libre o parado | **Libre**; los parados no aparecen hasta que arrancan |
| Contrataciones por aprobar, correo para ti, tope de gasto | **Te necesita** en una entrada «oficina» |

Reglas para que tenga sentido en una pantalla pequeña:

- **Un espacio por oficina** con `oficina` primero, `god` después y el resto
  en el orden de `Alt+1…9`. Los nombres son los mismos que en el PC.
- **`god` es la conversación principal.** Al tocarlo se abre su chat y se le
  escribe con la barra de la app, dictado incluido. Los trabajadores se miran;
  lo normal es hablar con `god`.
- **`oficina` no es el panel del PC encogido.** Es una lista de una columna con
  solo lo que espera una decisión tuya: aprobar o rechazar una contratación,
  leer y contestar un mensaje, reanudar a quien paró por gasto, y debajo una
  línea por agente. Se maneja tocando, sin atajos `Alt`.
- **Editar, conectores, instalar y exportar se quedan en el PC.**
- **El PC no se descoloca.** Mirar desde el móvil no debe encoger la terminal
  que tienes abierta en el escritorio. Solo cambia de tamaño al escribir.

## Fases

### 0. Probarlo hoy, sin código

Con cualquier cliente SSH (Termius, Moshi), no con la app de herdr. Entras,
escribes `herdr` y ves la sesión real en una columna.

1. Tailscale en el móvil y dentro de WSL, como un equipo más. El Tailscale de
   Windows no basta: WSL está detrás de su propia red. Necesita `systemd=true`
   en `/etc/wsl.conf`.
2. Servidor SSH en WSL, solo con clave y accesible solo desde Tailscale.
3. Que el PC no se suspenda y WSL no se apague al cerrar la ventana.

Sirve también de base para las demás fases: la app entra por el mismo camino.

### 1. Prueba del puente (decide si se sigue)

Un agente falso, un `herdr-core` aislado y tu móvil. Hay que confirmar:

- que la app muestra el estado que enviamos y su texto;
- que escribir y dictar llega bien al agente;
- qué pasa con el tamaño cuando PC y móvil miran a la vez;
- que si el puente muere, el agente sigue vivo.

Si el tamaño o la escritura fallan, se para aquí y queda la fase 0, o un
cliente de terceros que ya habla con herdr TUI (Collie, Heeler, Moshi).

### 2. El puente: `sb phone on | off | status`

- Crea en `hc` una entrada por agente vivo y la quita cuando se para.
- `sb` ya sabe el estado de cada agente por sus hooks: lo traduce a la tabla de
  arriba. No se adivina leyendo la pantalla.
- Cerrar una entrada en el móvil cierra la vista, nunca el agente.
- Apagado por defecto. Se enciende en Setup (`,`), que también dice qué falta:
  `hc`, SSH, Tailscale.

### 3. La entrada «oficina»

La lista táctil descrita arriba, reutilizando las acciones que ya existen.

### 4. Avisos

No he encontrado que la app oficial mande notificaciones con ella cerrada. Si
se confirma en la fase 1, la salida sería un aviso opcional por un servicio
como ntfy. Solo con «webdev te necesita», sin contenido, porque pasa por un
servidor ajeno.

## Seguridad

- **Quien entra por SSH controla el PC como tú.** Por eso, clave y Tailscale,
  y nunca un puerto abierto en el router.
- **Los agentes no deben alcanzar `hc`.** Su socket permite ejecutar programas
  fuera del sandbox. Hay que esconderlo de los agentes igual que el de herdr,
  y probarlo, antes de encender el puente. Hecho: `sb` crea y tapa las carpetas
  de `hc` al arrancar cada agente, aunque `hc` se instale después.
- Instalar el servidor SSH, Tailscale y cambiar WSL lo haces tú: piden `sudo`
  y abren tu equipo a la red.

## Alternativa descartada

Mover la oficina entera a `herdr-core`. La app funcionaría sin puente, pero se
perderían la barra lateral, los atajos, los popups y las acciones del plugin,
que son del TUI. Solo tendría sentido si herdr abandona el TUI.

## Formato del estado

Leído en el código de herdr-core 0.1.23 (`status.rs`), sin probar todavía con
la app:

`ESC ] 7501 ; state=…:kind=…:progress=…:app=…:title=…:msg=… ESC \`

`state` es `idle`, `working`, `done`, `blocked` o `error`. `kind` solo va con
`blocked`: `permission`, `question` o `auth`. `title` y `msg` van en base64.

Fuentes: [herdr.dev/mobile](https://herdr.dev/mobile/),
[herdr-core](https://github.com/herdrdev/herdr-core),
[trabajar desde el móvil](https://herdr.dev/tui/docs/how-to-work/),
[comparativa de clientes](https://www.bitdoze.com/best-herdr-clients/).
