# Instalar Scranton Branch para herdr en otro equipo

Sirve para Linux y para Windows con WSL2. En macOS es beta (sección «macOS»
más abajo): compila y pasa la CI, pero no se ha usado una oficina completa en
un Mac. Los comandos se ejecutan en la terminal de
Linux (en Windows, dentro de WSL, no en PowerShell).

## 0. Solo Windows: preparar WSL

En PowerShell como administrador, y reinicia si lo pide:

```powershell
wsl --install -d Ubuntu-22.04
```

Abre Ubuntu y crea tu usuario. Instala también en Windows una
[Nerd Font](https://www.nerdfonts.com) y elígela en Windows Terminal
(Configuración → Ubuntu → Apariencia → Tipo de letra). Sin ella, los iconos
salen como cuadros.

## 1. Paquetes del sistema

```sh
sudo apt update
sudo apt install -y git curl bubblewrap socat
```

En Fedora es `sudo dnf install git curl bubblewrap socat`; en Arch,
`sudo pacman -S git curl bubblewrap socat`.

`bubblewrap` y `socat` son obligatorios: sin ellos `sb` se niega a arrancar
agentes, porque irían sin sandbox.

## 2. Que `~/.local/bin` esté en el PATH

```sh
mkdir -p ~/.local/bin
grep -q '.local/bin' ~/.bashrc || echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc
export PATH="$HOME/.local/bin:$PATH"
```

## 3. herdr (0.9.5 o posterior)

```sh
curl -fsSL https://herdr.dev/install.sh | sh
herdr --version
```

## 4. Go (1.26 o posterior)

El Go de `apt` suele ser demasiado antiguo. Esto lo instala en tu carpeta,
sin `sudo`; `build.sh` lo encuentra ahí solo:

```sh
V=$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -1)
A=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
mkdir -p ~/.local/opt
curl -fsSL "https://go.dev/dl/$V.linux-$A.tar.gz" | tar -xz -C ~/.local/opt
~/.local/opt/go/bin/go version
```

## 5. Claude Code (y los otros motores que quieras)

```sh
curl -fsSL https://claude.ai/install.sh | bash
claude        # inicia sesión una vez y sal con /exit
```

Inicia sesión en cada equipo. No copies `~/.claude` de un equipo a otro: los
dos compartirían el mismo token y uno acabaría desconectado.

Codex, Gemini, OpenCode y demás son opcionales: instálalos e inicia sesión
igual antes de contratar un agente con ese motor.

## 6. El plugin

```sh
git clone https://github.com/diegodiaz1256/scranton-branch-herdr.git ~/scranton-branch-herdr
cd ~/scranton-branch-herdr
./scripts/build.sh --install
```

Clónalo en tu carpeta de Linux, no en `/mnt/c`, que es mucho más lento. No
borres ni muevas esa carpeta después: herdr ejecuta el plugin desde ella.

La primera compilación tarda unos minutos. Deja dos copias del mismo
programa: `bin/sb`, que usa herdr, y `~/.local/bin/sb`, que usan los agentes.

## 7. Activarlo en herdr

Abre herdr y ejecuta esto en uno de sus paneles:

```sh
herdr
```

```sh
cd ~/scranton-branch-herdr
herdr plugin link "$PWD"
sb keys install        # atajos Alt+…; antes hace copia de tu config.toml
```

Para ver en la barra lateral el correo, el rol y la tarea de cada agente,
añade esto a `~/.config/herdr/config.toml` (si ya tienes una sección
`[ui.sidebar.agents]`, cambia su `rows`):

```toml
[ui.sidebar.agents]
rows = [["state_icon", "agent", "$sb_mail", "$sb_cost"], ["$sb_role", "$sb_limit", "$sb_task"]]
```

```sh
herdr config check && herdr server reload-config
```

No instales `herdr integration install claude` con
`resume_agents_on_restore`: herdr reanudaría los agentes por su cuenta, sin
sandbox ni protecciones. `sb` ya los reanuda.

## 8. Comprobar

```sh
sb doctor              # todo de una vez; sale con error si algo falla
sb sandbox             # debe empezar por "bwrap"
herdr plugin list      # debe salir scranton-branch
sb keys                # los atajos
```

`sb doctor` mira el sandbox (bwrap y los espacios de usuario), la versión de
herdr y su socket, que el plugin esté enlazado a esta copia y activado, los
atajos, cada motor en el PATH y si existe su archivo de sesión (solo mira si
está, nunca lo lee), que el `sb` del PATH y el de los agentes
(`~/.local/bin/sb`) sean esta compilación, la pasarela de conectores de cada
oficina y los agentes que siguen con un sb viejo. De cada oficina mira
también el índice de memoria, los permisos que llevan mucho esperando o son
de un agente que ya no corre, los agentes fuera de su espacio de trabajo y
los conectores que fallan. Cada fallo trae el comando que lo arregla, y
`sb doctor --fix` hace los que no piden una decisión tuya. `sb doctor --json` da lo mismo para scripts. La
vista Setup del panel enseña las mismas comprobaciones.

## macOS

Los pasos de arriba valen casi igual; esto es lo que cambia. Está
comprobado en CI (macos-latest) pero todavía no se ha usado una oficina
completa en un Mac: considéralo beta.

1. **Paquetes** (en lugar del paso 1): instala las herramientas de línea de
   comandos (`xcode-select --install`) y [Homebrew](https://brew.sh). No hay
   que instalar `bubblewrap` ni `socat`: el sandbox es `sandbox-exec`, que ya
   viene con macOS.
2. **PATH** (paso 2): usa `~/.zshrc` en lugar de `~/.bashrc`:
   `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc`.
3. **herdr** (paso 3): el mismo instalador
   (`curl -fsSL https://herdr.dev/install.sh | sh`); mira herdr.dev si tu
   versión de macOS necesita otra vía. Hace falta la 0.9.5 o posterior.
4. **Go** (paso 4): `brew install go` (hace falta 1.26 o posterior; mira
   `go version`) o el paquete de https://go.dev/dl.
5. **Claude Code** (paso 5): la sesión de Claude está en el Llavero
   (Keychain) de macOS, no en un archivo; por eso `sb doctor` no la busca.
   Ejecuta `claude` una vez en la terminal e inicia sesión.
6. **Comprobar** (paso 8): `sb sandbox` debe empezar por `seatbelt`, y
   `sb doctor` debe dar `sandbox: seatbelt works`.

Diferencias a tener en cuenta:

- `sandbox-exec` no se puede anidar: si ejecutas `sb` dentro de otro sandbox,
  `sb doctor` falla en `sandbox` y `sb` se niega a arrancar agentes (falla
  cerrado, como en Linux sin bubblewrap).
- Dentro del sandbox, los agentes no pueden conectarse a los sockets de herdr
  ni ejecutar `open`, `osascript`, `launchctl` (arrancan programas fuera del
  sandbox) o `security` (enseña contraseñas del Llavero; se permite si expones
  al agente la sesión de `gh` o `git`). Por eso el inicio de sesión por
  navegador de una CLI no se abre desde dentro: inicia sesión antes en una
  terminal normal.
- **Atajos con Alt**: en un teclado español, Option escribe `@`, `#`, `|`, `[`
  y `]`. Haz que solo el Option *izquierdo* sea Alt y usa el derecho para los
  símbolos. Ghostty: `macos-option-as-alt = left`. iTerm2: Profiles > Keys >
  Left Option key: Esc+. Terminal.app no distingue los dos: usa otra terminal
  o los atajos con prefijo.
- macOS limita la ruta de un socket unix a 104 bytes. `sb` guarda sus sockets
  en `<estado>/run` y, si tu carpeta personal es tan larga que no cabrían,
  usa `~/.sb/run` y después `/tmp/sb-<uid>/run`.
- No hay `/proc`: `sb update` y los supervisores usan `ps` y la fecha del
  binario instalado para detectar procesos viejos. Los paneles (dashboards)
  viejos se recargan solos en unos segundos en lugar de cerrarse y abrirse.
- Docker Desktop, Colima, OrbStack, Rancher Desktop y Lima se reconocen y
  se niegan a los agentes salvo que la oficina les dé acceso a Docker.

No probado en un Mac real: un servidor herdr real con el plugin, agentes
dentro de seatbelt de punta a punta, el proxy de Docker Desktop/Colima, la
comprobación de proceso del relé SSH, el puente del móvil y los scripts
`scripts/e2e*.sh` (usan bubblewrap y `setsid`). Si algo falla, empieza por
`sb doctor`.

## 9. Primera oficina

```sh
sb office new miempresa --project ~/mi-proyecto
```

Se abre la oficina y arranca `god`, el orquestador. Nada más arranca solo.
La primera vez, Claude pregunta si confías en la carpeta del proyecto.

Si el producto tiene varios repos (backend y frontend uno al lado del otro),
añade los demás como carpetas de proyecto de la misma oficina:
`sb office project add ~/mi-proyecto-backend` (o Setup → *More project
folders*). El orquestador puede contratar en cualquiera de ellas, y el poder
de Git de god da lectura a los remotos de todas. La carpeta padre no entra.

| Tecla | Qué hace |
|---|---|
| `Alt+d` | panel de la oficina |
| `Alt+1`…`9` | ir al agente 1…9; si está parado, lo arranca |
| `Alt+a` | contratar un agente |
| `Alt+e` | editar el agente que tienes delante |
| `Alt+u` | abrir o cambiar de oficina |
| `Alt+x` | todas las acciones |
| `Alt+:` (teclado español) o `Alt+>` (americano) | menú rápido: todo, primero lo del agente en el que estás; configurable (abajo) |
| `Alt+k` | todos los atajos |

Puedes tener varias oficinas abiertas a la vez, cada una en su propio
espacio de trabajo. Al abrir otra mientras una está encendida, sb pregunta
antes: **mantenerla encendida y abrir la nueva** (Enter, lo normal),
**cerrarla y abrir la nueva** (`c`) o cancelar (Esc). En la lista, las que
están encendidas llevan `● running`, y `c` cierra la elegida. En herdr, los
agentes de una oficina que no sea `default` se llaman `<oficina>_<nombre>`
(por ejemplo `miempresa_god`); en sb, en el correo y entre ellos siguen
usando su nombre de siempre.

Dentro del panel: `w` muestra la pantalla de todos los agentes a la vez, `e`
edita el agente elegido, `,` abre los ajustes y lo que falta por instalar, y
`?` la ayuda.

### El menú rápido (`Alt+:`)

Con teclado español es `Alt+:` (Alt+Mayús+.); con teclado americano,
`Alt+>`. Es el sitio desde el que se hace todo: escribe para filtrar (cada
palabra tiene que estar en el título, la sección o el id), ↑↓ y Enter.
Arriba salen tus elementos fijados y los que más usas; luego **el agente
en el que estás** (mensaje, mandarle el texto seleccionado, guiarlo,
darle una tarea o programarle algo, interrumpir su turno con Esc,
pausar/detener, reiniciar retomando la sesión o empezar una sesión nueva,
cambiar modelo, esfuerzo, permisos, sandbox, nombre, rol, motor; su
bandeja, tareas, entregables, notas de memoria, coste, pantalla y
transcripción; una terminal en su carpeta, su worktree de git; moverlo
en el orden de Alt; despedirlo), los demás agentes, la oficina, las vistas
y tus elementos propios.

Se configura en `~/.local/state/scranton-branch-herdr/quick.json`
(`sb quick edit` lo abre en tu editor y lo comprueba; `sb quick list`
muestra los ids). También desde el menú: *Customize this menu* fija, oculta
y renombra sin tocar el archivo.

```json
{
  "pin": ["agent.model"],
  "hide": ["agent.fire"],
  "rename": {"agent.restart": "Reiniciar a {agent}"},
  "custom": [
    {"id": "revisar", "title": "Que {agent} revise la selección", "prompt": "Revisa esto:\n\n{selection}"},
    {"id": "tests", "title": "Pasar los tests en su carpeta", "shell": "go test ./... 2>&1 | tail -n 40"}
  ]
}
```

Cada elemento propio lleva uno de `prompt` (se escribe en la sesión del
agente), `shell` (se ejecuta en un panel nuevo, en la carpeta del agente),
`view` (una vista del panel) o `action` (una acción del plugin). En
`shell`, el texto seleccionado llega en la variable `$SB_SELECTION`, nunca
dentro del comando: unas comillas o un `$(...)` en la selección no se
ejecutan. Si el archivo tiene un error, el menú lo dice en su primera línea
y sigue funcionando.

### Enlaces a entregables

Cuando un agente te entrega un archivo escribe un enlace como
`http://sb.localhost/miempresa/research/2026-01-31-tema/informe.md`. En Windows Terminal pon `"experimental.detectURLs": false` en `profiles.defaults` de su `settings.json`, o Windows Terminal abre el link en el navegador antes de que herdr vea el clic.
Ctrl+clic en él abre el panel de la oficina en Entregables (Deliverables),
con ese archivo elegido y su vista previa. Lo hace el plugin (un
`[[link_handlers]]` de herdr); no hay que tocar `config.toml`, solo volver a
enlazar el plugin tras actualizar (`herdr plugin link "$PWD"`) y reiniciar
los agentes que ya estaban en marcha. Los demás enlaces se abren como
siempre (las webs en el navegador).

- Hace falta `ui.mouse_capture = true` en herdr (es lo normal).
- En Windows Terminal pon `"experimental.detectURLs": false` en su
  `settings.json`; si no, Windows Terminal abre el enlace en el navegador
  antes de que herdr vea el clic.
- Sin ratón: selecciona la ruta y elige *Office: open a deliverable link*
  en la paleta de comandos, o ejecuta `sb open <enlace|ruta>`.

Dentro de la vista previa de Entregables, los enlaces de un `.md` también se
pulsan: los relativos (`./review.md`, `../sprint/plan.md`) se leen desde la
carpeta del archivo, `research/...` desde la oficina, y los
`http://sb.localhost/...` tal cual. Un nombre de archivo entre comillas
invertidas (`` `deferred.md` ``) que existe a su lado o en `research/` es
enlace también. Un clic abre ese archivo en la misma vista; Retroceso
(Backspace) vuelve al anterior. Los agentes ya citan otros archivos como
enlaces Markdown; para un archivo antiguo, `sb links fix [--dry-run]
archivo.md` convierte esos nombres entre comillas invertidas en enlaces
relativos.

### Secretos y runners

Los agentes pueden USAR un secreto sin VERLO nunca. En el panel: la vista
**Secrets** (`V`, o `,` → *Secrets & runners*). Un secreto es un valor que
escribes una vez (se guarda 0600 en la carpeta `secrets/`, que ningún
agente puede leer), una referencia de 1Password `op://bóveda/elemento/campo`
(se lee con `op` al usarla) o `env:NOMBRE`, una variable del entorno donde
corre sb (se lee al usarla). No se vuelve a mostrar y nunca entra en el entorno, los archivos,
el prompt ni la salida de un agente.

Un **runner** es un comando tuyo (tests contra una base de datos, una
migración, un despliegue) con los secretos que recibe. El agente lo pide
por su nombre (`runner_run`); no puede cambiar el comando ni añadir
argumentos. Se ejecuta en la carpeta del agente, dentro de un sandbox como
el suyo, con los secretos solo en el entorno de ese proceso, y la salida
vuelve con cada secreto tapado (`***`, también en base64, URL y JSON).

```sh
sb secret set STRIPE_KEY            # el valor por la entrada estándar, sin eco
sb runner add deploy --secret STRIPE_KEY -- ./deploy.sh
sb runner asks                      # lo que espera tu respuesta
sb runner approve run-…             # o deny
sb secret import .env               # cada NOMBRE=valor; el archivo queda, bórralo tú
sb runner grants                    # lo que aprobaste; sb runner revoke --agent jim
```

La vista **Secrets** tiene cuatro secciones (`v` o ←→ cambia, `/` busca):

- **Secrets**: `n` añadir · `e` editar (nombre, nota, agentes) · `r` valor
  nuevo · `w` quién (marcas los agentes) · `t` probar (¿se resuelve? cuántos
  caracteres; nunca el valor) · `u` dónde se usa · `y` copiar el nombre ·
  `R` renombrar (los runners lo siguen) · `D` copiar a otra oficina · `I`
  importar un `.env` · `d` quitar.
- **Runners**: `n` añadir · `e` editar · `r` ejecutar ahora · `A` ejecutar
  como un agente (en su carpeta y su sandbox) · `p` apagar/encender · `m`
  aprobación · `s` secretos (marcas) · `h` historial · `R` renombrar · `C`
  duplicar · `d` quitar.
- **Requests**: lo que espera tu respuesta (con lo que cambió desde tu
  último sí) y después el historial del log de la oficina: `y` aprobar (una
  propuesta: revisar y añadir) · `a` siempre · `n` no · `e` editar la
  propuesta y añadirla.
- **Grants**: lo que aprobaste por agente y runner: `d` revocar · `D` todo
  el agente · `r` todo el runner.
- En cualquier sección: `L` bloquea todos los runners (nadie los ejecuta,
  tú tampoco) · `X` exporta los metadatos (nunca un valor) · `F` la carpeta
  de secretos.

Por defecto (`on-change`) te pregunta otra vez si el agente cambió archivos
desde la última vez que lo permitiste: aparece un aviso de herdr y la
pregunta en *Requests* de la vista Secrets (`y` ejecutar, `a` siempre para ese agente,
`n` no). Un agente también puede **proponer** un runner (`runner_propose`):
tú ves el comando exacto, puedes editarlo y escribes allí el valor de los
secretos que falten; el agente solo sabe si dijiste que sí o que no.

### CA corporativa o proxy con inspección TLS

Si la red de la empresa inspecciona el TLS o tus servicios usan una CA
privada, configúrala una vez:

```sh
sb config set ca_bundle ~/corp-ca.pem            # esta oficina
sb config set ca_bundle ~/corp-ca.pem --global   # todas las oficinas sin ajuste propio
sb config get ca_bundle
```

Llega a los conectores, al broker REST, a los disparadores (`gh`, `glab`) y a
los agentes, en la variable de cada runtime: `NODE_EXTRA_CA_CERTS`,
`SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` y
`NODE_USE_SYSTEM_CA=1`. Las que sustituyen el almacén del sistema apuntan a
un fichero con las raíces del sistema más tu CA. El PEM se copia: si cambia,
vuelve a ponerlo. Los servidores que ya corren por el gateway se reinician
con el ajuste en su siguiente llamada; los agentes lo reciben al arrancar.
`sb connectors test` hace además una llamada real de solo lectura a la API
(GitHub, GitLab, Slack, Notion, Sentry) y, si falla por un certificado, lo
dice. En macOS, `gh` y `glab` leen el Llavero: añade allí la CA para ellos.

### Disparadores (webhooks, Slack, GitHub, GitLab, Linear)

Un disparador convierte algo de fuera en una petición a un agente, una
tarjeta de tareas o un temporal. El texto externo llega marcado como datos
de fuera, no como órdenes.

```sh
sb trigger add webhook --to jim       # imprime la URL con su token secreto
sb trigger add webhook --auth github --make task   # firma X-Hub-Signature-256
sb trigger add github --repo acme/app --label agent --to jim   # con gh, cada 2 min
sb trigger add gitlab --repo grupo/app --label agent           # con glab (su login, o --key-secret GITLAB_TOKEN)
sb trigger add webhook --auth gitlab --make task   # token X-Gitlab-Token
sb secret set LINEAR_API_KEY && sb trigger add linear --label agent
sb secret set SLACK_APP_TOKEN && sb secret set SLACK_BOT_TOKEN && sb trigger add slack
sb trigger list | history | test <id> | off <id>
```

El servidor de webhooks escucha solo en `127.0.0.1:8787`. Para recibir
llamadas de fuera usa un túnel a ese puerto (cloudflared, ngrok,
`tailscale funnel`). Los tokens de Slack y Linear se leen del almacén de
secretos; los disparadores y su historial viven en la carpeta `secrets/`,
que ningún agente lee. En el panel: `S` y luego `v`.

### Hora de cerrar

`sb office close --graceful` (o la acción **Office: closing time**) pide a
cada agente que guarde su trabajo (commit en su rama si trabaja en un
worktree), apunte en `memory.md` dónde lo deja y conteste ACK; cierra
cuando todos contestan o a los 5 minutos. `sb office graceful on` lo hace
por defecto; `--now` cierra sin esperar.

### Disyuntor por señales

Además de los topes de gasto, el disyuntor vigila tormentas de errores de
la API, la velocidad de tokens y el tiempo sin progreso:

```sh
sb limits set token_velocity_per_min 20000
sb limits set no_progress_mins 20
sb limits set breaker_ladder halt      # steer (por defecto), halt o stop
```

Cada disparo queda en el registro, avisa y se ve en Cost / Limits.

### Git por SSH

- **Git por SSH a través de la oficina** (apagado por defecto). En el
  formulario de editar un agente, *Git over SSH through the office*, o
  `sb access git on jim`. Une SSH a git: el git del agente usa `sb git-ssh`
  como su ssh (`GIT_SSH_COMMAND` y además un `ssh` de sb al principio de su
  `PATH`, porque la sandbox nativa de Claude Code sustituye
  `GIT_SSH_COMMAND` por su propio `ssh` con proxy; ese `ssh` es entonces el
  de sb) y habla por un socket unix con su supervisor, fuera del
  sandbox. El supervisor solo acepta los servicios de git (`git-upload-pack`,
  `git-upload-archive`, `git-receive-pack`, `git-lfs-authenticate`,
  `git-lfs-transfer`) sobre una ruta de repositorio validada, comprueba las
  reglas del agente y ejecuta tu `ssh` real (lista de argumentos, sin shell,
  `BatchMode`, sin reenvíos ni tty) con tu `~/.ssh` y tu ssh-agent. El agente
  nunca recibe `SSH_AUTH_SOCK` ni ve tus claves.
- Reglas por agente (`host:repo` y `read` o `write`):
  `sb access git allow jim github.com:org/proj write --refs 'sb/jim/*'`,
  `sb access git rules jim`, `sb access git deny jim github.com:org/proj`.
  Sin `--port`, `allow` usa el puerto del remoto del proyecto para ese host y
  repositorio (`ssh://git@host:7999/...` da `port=7999`) y avisa si ya hay
  una regla para el mismo repo en otro puerto. `deny` quita solo la regla
  indicada (con reglas en varios puertos pide `--port N`) y nunca apaga el
  acceso Git, aunque no quede ninguna regla.
  Al activarlo, un agente sin reglas recibe reglas de lectura para los
  remotos de su proyecto tal como están en ese momento, guardadas con las de
  la oficina; nunca se vuelven a leer del `.git/config`, que el agente puede
  editar (un remoto que añada ahí no abre nada). Escribir siempre necesita
  una regla. Un repositorio sin regla se rechaza con el
  comando exacto en el stderr del agente y te llega una petición en *Requests*
  de la vista Secrets (`y` una vez, `a` siempre, `n` no). En un push,
  *siempre* crea una regla de escritura limitada a las ramas que ese push
  actualiza; `main` y `master` nunca entran (siguen protegidas).
- Pushes: el supervisor lee los comandos de actualización de refs que git
  envía antes del paquete. `--refs` limita las ramas o refs (`<agent>` es el
  nombre del agente); `main` y `master` quedan protegidas salvo
  `--allow-default-branch`; borrar refs requiere `--allow-delete`. Un push
  firmado o ilegible se rechaza. Cada llamada queda en el log de la oficina.
- Qué protege: la clave no entra en el sandbox, el agente no obtiene shell ni
  otro comando en el servidor, solo toca los repositorios listados y solo los
  refs permitidos. Qué no: lo que el servidor permita a la clave de ese
  repositorio (un push forzado a un ref permitido no se distingue antes de
  recibir el paquete: usa `--refs` y la protección de ramas del servidor),
  los remotos https (el *credential helper* de git es aparte y no está
  cubierto) y la transferencia de datos de LFS, que va por https.

### SSH, Docker, herramientas web y modelos por defecto

- **SSH en bruto a través de la oficina** (apagado por defecto; cualquier
  comando y cualquiera de tus claves: prefiere git por SSH). En el
  formulario de editar un agente, *Raw SSH through the office*, o
  `sb access ssh on jim`. El
  agente hace `git push`/`pull` por SSH desde su sandbox sin ver tus claves:
  firma tu ssh-agent, fuera. Solo para los hosts permitidos (`github.com` por
  defecto; `sb access ssh-hosts github.com,gitlab.ejemplo.org`) y después de
  que apruebes ese agente para ese host en *Requests* de la vista Secrets
  (`y` una vez, `a` siempre, `n` no). `sb access grants` y
  `sb access revoke jim` las listan y las quitan. Hace falta OpenSSH 8.9 o
  posterior. Cada firma queda en el log de la oficina.
- **Docker a través de la oficina** (apagado por defecto). En el formulario
  de editar un agente, *Docker through the office*, o
  `sb access docker read|manage|off jim`. El socket de Docker equivale a
  root en el equipo, así que ningún agente lo ve (ni el tuyo, ni el de
  Docker Desktop, rootless o Podman). El agente activado recibe su propio
  socket (`DOCKER_HOST`), un proxy que filtra la API: en *read* solo mira
  (listas, inspect, logs y stats de lo suyo); en *manage* también crea,
  arranca, para, borra, hace exec, build y pull. Todo lo que crea lleva las
  etiquetas `sb.office` y `sb.agent`, y nada sin ellas se toca. Se rechazan
  `--privileged`, `--cap-add`, `--device`, `--gpus` (salvo
  `sb access docker gpu on`), `seccomp`/`apparmor=unconfined`, los modos
  `host` (red, pid, ipc, uts, userns), sysctls y montajes fuera de las
  carpetas del agente (con los enlaces resueltos; nunca el socket, `/proc`,
  `/etc`, `~/.ssh` ni la carpeta de secretos). Límites por defecto por
  contenedor: 2 GB, 2 CPU, 512 procesos (`sb access docker limits …`).
  Lista de imágenes permitidas: `sb access docker images 'python:*'`.
  Aprobación (`sb access docker approval none|first|every`, `first` por
  defecto): la primera ejecución de cada imagen y el primer build te
  preguntan en *Requests* de Secrets. Cada llamada queda en el log.
  `sb access docker prune jim` borra lo suyo; al despedir a un agente se
  ofrece.

  **Lo que sigue siendo arriesgado**: un contenedor comparte el kernel del
  equipo (un exploit del kernel sale de él; Docker rootless o gVisor lo
  reducen); con un daemon rootful, el root del contenedor puede dejar
  archivos set-uid en una carpeta montada con escritura (mejor Docker
  rootless, o montar con `:ro`); hay una carrera corta si el agente cambia
  una carpeta por un enlace justo entre la comprobación y el montaje; las
  políticas de reinicio arrancan contenedores sin pasar por el proxy; los
  contenedores salen a la red y `-p 8080:80` escucha en todas las
  interfaces; los límites son por contenedor, así que muchos contenedores
  aún pueden agotar memoria o disco; y una imagen permitida puede ser
  maliciosa. Un daemon expuesto por TCP (`tcp://localhost:2375` en Docker
  Desktop) no se puede ocultar: déjalo apagado.
- **Herramientas web** (`web_fetch`, `web_search`): las ejecuta la oficina
  fuera del sandbox. Por defecto activas para pi, opencode y crush, y
  apagadas para claude, codex y gemini (*Office web tools* en el formulario,
  o `sb access web on jim`). `web_fetch` nunca abre direcciones privadas,
  locales o de metadatos de la nube. Para `web_search`, guarda la clave como
  secreto y elige el buscador:
  `sb access search brave --secret BRAVE_API_KEY` (o `tavily`), o
  `sb access search searxng --url http://127.0.0.1:8888`.
- **Modelo y esfuerzo por defecto** para god, contrataciones y temps: en
  los ajustes de la oficina o con
  `sb office settings --hire "claude=sonnet/medium" --temp "claude=haiku/low"`.
- **Modelos locales** (pi, opencode, codex): si tienes Ollama
  (`127.0.0.1:11434`), LM Studio o vLLM en marcha, el selector de modelos
  muestra sus modelos (`ollama/qwen3:30b`) y sb los configura solo para ese
  agente.

## Lo que te avisa sb

- **Permisos de los agentes.** Cuando un agente pide permiso para una
  herramienta, sale un aviso de herdr y la petición aparece arriba en la
  vista Hires del panel (`6`): `l` lo permite una vez, `L` siempre (en esa
  sesión), `d` lo deniega con una nota y `v` muestra la petición entera. El
  número de la barra lateral cuenta también estas peticiones. La misma
  pregunta sale en el panel del agente: contesta donde quieras; la primera
  respuesta cierra la otra y el log guarda dónde se contestó. El orquestador
  no se bloquea: ya no recibe la pregunta. Si prefieres el diálogo en la
  sesión de god (como antes), `sb config set approvals orchestrator`; ese
  diálogo se cierra solo si contestas antes en otro sitio.
- **Un agente que se cae una y otra vez.** Tras 3 salidas en 5 minutos
  espera: sale un aviso, el panel lo marca `crashed` y la barra lateral
  `✖ crashed`. Enter en su panel, `r` en el panel de la oficina o
  `sb restart <nombre>` lo arrancan otra vez.
- **Límites del plan.** Un aviso cuando la ventana de 5 horas o la semanal
  pasa del 80 % y otra vez del 95 % (una vez por ventana). Cambia los niveles
  en Setup → ajustes de la oficina, *Usage alerts at* (`70,90` u `off`).
- **Ir a un agente.** `Alt+J` lista todos los agentes (más de nueve
  también): escribe parte del nombre y Enter. `Alt+N` va al que más te
  necesita: un permiso o una pregunta, un agente caído, correo para ti, uno
  parado con correo sin leer. Pulsado otra vez pasa al siguiente. Si ya
  tenías los atajos, repite `sb keys install`.
- **Mensajes largos.** Un mensaje tuyo con varias líneas o de más de 4000
  caracteres se guarda entero en `agents/<nombre>/inbox/attachments/` y al
  agente se le escribe una línea que le dice que lo lea.

### Revisar y fusionar el trabajo de los agentes

Un agente contratado con worktree (`sb hire kim --worktree`, o el
interruptor *Own worktree* del formulario) trabaja en su propia rama
`sb/kim/work`. Como corre en un sandbox, no puede fusionar ni hacer push:
eso lo haces tú.

En el panel, la vista **Changes** (`C`) muestra cada repositorio de la oficina
y, debajo, sus ramas: la de cada checkout con los agentes que trabajan en él
(no hace falta worktree de sb), las de los worktrees, las enviadas por el
acceso git de la oficina, las usadas hace poco y las que tienen un merge
request abierto. De cada una: commits por delante y por detrás de su base,
líneas, archivos, lo que falta por confirmar o por enviar, la petición de merge
de god, los conflictos con otros agentes y su pull request o merge request
(pipeline, aprobaciones, hilos abiertos y qué lo bloquea), lo abriera quien lo
abriera. Al final, qué agentes no salen y por qué. GitHub se lee con `gh`;
GitLab con `glab` o con el token de un conector GitLab. Hace falta tener sesión
en tu host (`glab auth login --hostname H`): a otros hosts no se pregunta. Se
leen cada minuto con la vista abierta, o con `r`; `o` abre el elegido en el
navegador. `v` cambia a un árbol: cada rama bajo aquella de la que salió, con
los agentes que la tienen abierta ahora y su estado, los commits que añade y su
último commit (si no se puede saber de dónde salió, cuelga de la principal y lo
dice). Enter abre sus archivos y otra
vez Enter el diff (lado a lado con 140 columnas o más; `s` cambia). En el
diff: ↑↓ se mueven, espacio marca un rango, `c` escribe un comentario y `R`
envía todos los comentarios al agente en un solo mensaje (archivo:línea, las
líneas citadas y tu comentario), o como nota en su turno si está trabajando.
`m` fusiona, `p` abre un pull request o merge request, `t` solo prueba el resultado, `X`
rechaza la petición de god, `u` repite la preparación del worktree y `K`
muestra los checkpoints de cada turno.

```sh
sb merge kim --squash --test "go test ./..."   # o --rebase, o --pr (gh o glab)
sb merge kim --test mis-tests --cleanup        # un runner por su nombre; luego borra worktree y rama
sb merge kim --ask-description                 # pide a kim que escriba PR.md en su carpeta
sb merge requests | reject kim | overlaps | pr-checks kim
```

El merge se prueba primero en un worktree temporal: si hay conflictos se
listan y no se mueve nada; si no, se ejecutan los tests ahí y, si fallan,
se detiene (salvo `--force`). Solo entonces avanza la base (fast-forward).
Con `--pr` se hace push de la rama y se abre el pull request con `gh`, o el
merge request en GitLab con `glab` o el conector. Tras un merge, las tarjetas de esa rama quedan
hechas y god recibe el aviso. god solo puede *pedir* un merge
(`merge_request`); lo apruebas tú en Changes.

Cada minuto se comparan las ramas de los agentes: si dos tocan los mismos
archivos y chocarían al fusionarse, Changes lo avisa y god recibe un correo
(una vez por conflicto) con un orden de merge sugerido.

Preparación por worktree: `sb worktree config --setup "npm ci" --teardown
"docker compose down" --env-template .env.example --ports 10` (o
`.sb/worktree.json` en el repositorio, o los campos del formulario de
contratar/editar). La preparación se ejecuta una vez, en el sandbox del
agente, antes de que arranque (registro en `agents/<nombre>/worktree-setup.log`).
Cada agente recibe `SB_AGENT` y su propio bloque de puertos (`PORT`,
`SB_PORT_BASE`, `SB_PORT_COUNT`, desde 20000) para que dos servidores de
desarrollo no choquen; `sb worktree env kim` los muestra.

Checkpoints: al final de cada turno se guarda una instantánea de los
archivos del worktree en `refs/sb/<agente>/turn-N` (sin tocar el árbol, el
índice ni la rama; se guardan los últimos 20). `K` en Changes, o
`sb worktree rollback kim N`, devuelve los archivos a ese turno (el estado
anterior queda como otro checkpoint y el agente recibe un aviso). Detén
antes al agente si está trabajando.

### Zonas de sensibilidad (política de IA de la empresa)

Una política define niveles de confidencialidad ordenados
(`public < internal < confidential < restricted`, con los nombres que quieras),
qué permite cada nivel y la **habilitación** (clearance) de cada agente. Las
carpetas, conectores, secretos, runners y entregables llevan una **etiqueta**.
Sin política la oficina funciona como siempre. La política, su diccionario y el
mapa del gateway viven en la carpeta de secretos de la oficina, que ningún
agente puede leer; solo tú los cambias (`sb policy` se niega a ejecutarse con
`SB_AGENT` puesto, tampoco god puede).

```sh
sb policy init                                  # plantilla (o --from empresa.yaml)
sb policy import empresa.yaml --dry-run         # primero el diff
sb policy import empresa.yaml                   # versionada, con diff y registro
sb policy clear ana confidential                # habilitación (o sb edit ana --clearance confidential)
sb policy label path '~/trabajo/finanzas/**' restricted
sb policy label connector crm confidential
sb policy check                                 # ¿arrancaría cada agente con esta política?
sb policy signoff                               # correo retenido para tu aprobación
sb policy intake add from connector when label>=confidential   # retener trabajo entrante para tu revisión
sb policy explain "texto a comprobar"           # simulacro: entidades, qué haría cada nivel, qué reglas lo retienen
sb policy gateway                               # estado del gateway de IA
```

El formato del fichero (YAML o JSON), los puntos donde se aplica (arranque,
sandbox, conectores, secretos, runners, correo, entregables, memoria, web,
disparadores) y los límites están en [Sensitivity zones](policy.md)
(en inglés). En resumen:

- Un agente **no arranca** si su motor, modelo o endpoint no cumple su nivel
  (por ejemplo `restricted` solo con modelos locales o endpoints de empresa con
  retención cero), si va sin sandbox del SO por encima del nivel más bajo, o
  si una carpeta de trabajo está etiquetada por encima de su habilitación.
- Lo etiquetado por encima de su nivel **se oculta** (bwrap/seatbelt/Claude
  `denyRead` y la guarda de herramientas, que relee las etiquetas en cada
  llamada); conectores, secretos y runners por encima de su nivel no se le
  conceden.
- El correo de un nivel alto a un agente de nivel bajo se **bloquea**, se
  **redacta** o queda **retenido** en la cola de aprobación
  (`sb policy signoff approve|reject`, o *Setup → Sensitivity zones*).
- **Revisión de entrada**: tú decides qué trabajo entrante se retiene antes de
  llegar a su destinatario (normalmente god). Las reglas (`intake:` en la
  política, o `sb policy intake add from X [to Y] [when Z]`) filtran por origen
  (`human`, `trigger[:nombre]`, `agent[:nombre]`, `connector[:nombre]`),
  destinatario (`god`, `agent:NOMBRE`) y condición (`always`, `detected`: el
  gateway halla algo sensible, o `label>=NIVEL`: el origen está etiquetado a
  ese nivel o más). Lo retenido va a la misma cola (`sb policy signoff`):
  aprobar, aprobar redactado (`--redacted`), redirigir a otro agente
  (`--reroute AGENTE`), editar o rechazar con motivo. Para conectores se retiene
  el *resultado* de la llamada: el agente recibe «esperando la revisión del
  humano: vuelve a llamar tras aprobar» y el reintento pasa. Requiere política
  (`sb policy init`). `sb policy explain [--to AGENTE|--level NIVEL] TEXTO|-`
  es el simulacro: muestra qué detectaría y cómo saldría el texto hacia el
  modelo en cada nivel, sin registrar los valores.
- Con `gateway.required` el supervisor arranca un proxy local (gateway de IA)
  entre el CLI y la API del modelo: detecta correos, teléfonos, IBAN, tarjetas
  (Luhn), DNI/NIE, IP, claves, valores de la bóveda y tu diccionario, y los
  sustituye por marcadores estables (`«PERSON_n»`), o los enmascara,
  generaliza o bloquea según la política. Las respuestas, también en
  streaming, recuperan los valores reales. Si el gateway no arranca, el agente
  no arranca. Motores admitidos: claude (`ANTHROPIC_BASE_URL`) y, con clave de
  API compatible con OpenAI, codex, opencode y pi; el resto se rechaza en esos
  niveles.
- El gateway recarga las reglas en caliente: tras `sb policy import` (o un
  secreto nuevo en la bóveda) aplica las nuevas antes de la siguiente
  petición, sin cambiar los marcadores ya dados. `sb policy gateway` muestra
  qué versión de la política tiene cargada cada uno. El nivel del agente sí
  espera a que se reinicie.
- Hosts internos: con `dictionary.internal_domains: [corp.example]` los hosts
  de esos dominios salen como `«GITLAB_HOST_1»`, `«ATLASSIAN_HOST_1»`… según
  el tipo de servicio (`host_kinds` para tus propios patrones), y con
  `host_keep_path: true` la URL conserva esquema y ruta:
  `https://«GITLAB_HOST_1»/grupo/proyecto/-/merge_requests/92`.
  `sb policy explain` dice qué regla detectó cada tramo.
- En los textos de ejemplo escribe los marcadores como `«PERSON_n»`: los que
  cites con número (`«PERSON_3»`) quedan reservados y nunca se asignan a un
  valor real.
- El prompt del agente lleva un bloque generado con su habilitación, lo que no
  puede ver, tu texto de zona y las reglas de manejo de datos sensibles.

Límites: el gateway protege el canal con el modelo, no la red del shell ni los
conectores; la detección no inventa nombres que no estén en el diccionario;
`tasks.json` y `board.md` son compartidos y no se filtran.

## Dónde se abre una oficina

Por defecto cada oficina se abre en un workspace limpio, solo para ella (el
suyo de antes si herdr aún lo tiene y solo contiene sus pestañas), nunca en
el que estás: así no se mezclan shells ni pestañas viejas con sus agentes y
varias oficinas pueden estar abiertas a la vez. `sb office tabs ask|close|keep`
(o `sb office open <nombre> --tabs ...`) la abre en tu workspace y decide qué
pasa con las pestañas que hay: `ask` las lista en el diálogo (shell en reposo
o lo que ejecutan; cerrar una que ejecuta algo la mata) y ofrece Workspace
propio, Cerrarlas, Conservarlas y recordar la elección; `close` las cierra;
`keep` las deja. `sb office tabs own` vuelve al valor por defecto y
`sb office tabs` lo muestra. Tu pestaña, las de oficinas abiertas y los
paneles de sb nunca se cierran; sin pantalla donde preguntar (CLI, móvil,
arranque), `ask` conserva las pestañas y avisa de cuántas hay.

## Cambiar el nombre de una oficina

```sh
sb office rename miempresa otronombre
```

O `r` en la lista de oficinas (`Alt+u`). El nombre nuevo sigue las reglas
de una oficina nueva y no puede estar usado en la sesión de herdr. Solo se
renombra una oficina cerrada: si está abierta, la lista ofrece **Close and
rename** y el comando pide `--close`. Se mueven sus carpetas y sb corrige
todas las rutas que guarda (arranque de cada agente, configuración, tareas
programadas, conectores, worktrees con `git worktree repair`, la oficina
de cada workspace). Los workspaces de herdr que aún llevan el nombre viejo
pasan a llevar el nuevo. Las conversaciones de Claude de los agentes que
trabajan dentro de la oficina (`god`, worktrees) se copian para que
continúen. El historial (registro y correo) se queda como se escribió.
`default` no se puede renombrar: exporta e importa con otro nombre.

## Traer tus oficinas del otro equipo

En el equipo viejo:

```sh
sb office export miempresa -o miempresa.sboffice
```

Pasa el archivo al nuevo y allí:

```sh
sb office import miempresa.sboffice --project ~/mi-proyecto
sb office open miempresa
```

Se mueven agentes, correo, tareas, memoria, límites y los nombres de los
conectores. No se mueven las claves de los conectores (la importación dice
cuáles hay que volver a poner), las sesiones de los agentes (empiezan una
nueva) ni el código del proyecto: clónalo aparte. El archivo contiene el
correo y la memoria de la oficina; trátalo como privado.

Si la oficina es muy grande, la importación no se para: deja fuera cada
archivo de más de 32 MiB, y los que ya no caben en 256 MiB en total
(primero entran agentes, correo, tablero y tareas, y la investigación
al final). Al terminar lista lo que dejó fuera (ruta, tamaño y motivo).
`--include-large` lo trae todo, sea cual sea su tamaño, y
`--no-research` deja fuera toda la carpeta de investigación.

Desde la app también se traen sus APIs REST (por ejemplo un Jira) como
conectores REST, con su URL, su autenticación y qué agentes las usan. La
app guarda sus claves cifradas con el almacén de claves del sistema, y
solo ella puede leerlas. Por eso cada API llega como «necesita su clave»:
ponla con `sb connectors edit <id> --token TOKEN`.

## Opcional: buscar en la memoria por significado

Sin esto, la búsqueda es por palabras. Lo más fácil es hacerlo desde el
panel: `Alt+d`, `,` (Setup), elige «Search by meaning» y pulsa Enter. A mano:

```sh
sudo apt install -y pipx
pipx install mempalace
sb memory download-model
sb memory status       # "semantic (mempalace)"
```

## Opcional: verla en el móvil

Con la app oficial Herdr Mobile: [MOVIL.es.md](MOVIL.es.md).

## Actualizar

En un panel de herdr:

```sh
cd ~/scranton-branch-herdr
git pull
./scripts/build.sh --install
herdr plugin link "$PWD"
sb keys install
```

Los agentes en marcha siguen con la versión anterior hasta que se cierran y
se vuelven a arrancar.

## Desinstalar

```sh
sb keys uninstall
herdr plugin unlink scranton-branch
rm ~/.local/bin/sb
```

Las oficinas se quedan en `~/.local/state/scranton-branch-herdr`. Borrar esa
carpeta las elimina para siempre, con su correo y su memoria.

## Si algo falla

| Síntoma | Solución |
|---|---|
| No sabes qué falla | `sb doctor` lo dice, con el comando que lo arregla. |
| Una línea amarilla «starts without …» en el panel de un agente | Una clave o variable no se pudo leer al arrancar (1Password bloqueado, un `env:NOMBRE` sin definir). Arréglala en Setup y pulsa `r` en el panel. |
| Se acumulan worktrees de agentes despedidos | `sb worktrees` los lista; `sb worktrees --prune` borra los ya fusionados y limpios (pregunta antes). |
| `Go is required` | Repite el paso 4. |
| `sb: command not found` | Repite el paso 2 y abre una terminal nueva. |
| El agente no arranca y habla del sandbox | `sb sandbox` dice qué falta. En Ubuntu 24.04 o posterior, mira abajo. |
| `Alt+…` no hace nada | Ejecuta `sb keys install` dentro de herdr. Si te conectas con `--remote-keybindings`, sal y vuelve a entrar. |
| `Alt+1`…`9` no cambia de agente | Si tu `config.toml` tiene un `[keys.indexed]` tuyo, manda ese. Quítalo y repite `sb keys install`. |
| `Alt+N` dice que la oficina está cerrada | Ábrela con `Alt+u`. |
| Una acción falla | `herdr plugin log` muestra el error. |
| Cambiaste de cuenta (`/login`, `codex login`) y los agentes siguen "limited" | Con Claude se levanta solo en segundos. Si no: `sb limits clear --all`, la acción *Office: clear usage limits* o `L` en Cost / Limits. |
| Iconos como cuadros | Falta la Nerd Font del paso 0. |

**Ubuntu 24.04 o posterior.** AppArmor impide a `bubblewrap` crear el
sandbox. Este perfil se lo permite solo a `/usr/bin/bwrap`. A cambio,
cualquier programa puede crear esos espacios aislados a través de `bwrap`,
que es lo que Ubuntu restringe por defecto:

```sh
sudo tee /etc/apparmor.d/bwrap >/dev/null <<'EOF'
abi <abi/4.0>,
include <tunables/global>

profile bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
  include if exists <local/bwrap>
}
EOF
sudo systemctl reload apparmor
```
