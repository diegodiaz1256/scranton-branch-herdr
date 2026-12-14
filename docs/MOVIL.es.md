# La oficina en el móvil

Con la app oficial [Herdr Mobile](https://herdr.dev/mobile/) (iPhone y Android).

## Qué se ve

| En la oficina | En la app |
|---|---|
| Un agente pide permiso | `god` **te necesita**: lo abres y contestas ahí |
| `god` ha terminado | **Terminado**, hasta que lo abres |
| Un agente trabaja | **Trabajando**, con la herramienta actual |
| Un agente está libre | **Libre**, con la última línea de su respuesta |
| Contratación por aprobar, correo para ti o tope de gasto | `office` te necesita |

- **`god`** es el chat: lo abres y le escribes o le dictas.
- **`office`** es la lista de lo que espera tu decisión. Toca una entrada, o
  escribe su número. Los mensajes se contestan escribiendo.
- Los agentes parados no salen. Aparecen al arrancar en el PC.
- Mientras miras un agente, su panel del PC se ve a tamaño de móvil. Al salir
  recupera el suyo.
- Quitar una entrada en la app cierra la vista, no el agente.
- Editar, contratar desde cero, conectores e instalar se hacen en el PC.

## Instalarlo

**Antes de empezar:** quien entre por SSH controla el PC como tú. Usa clave,
Tailscale y nunca un puerto abierto en el router.

Todo se hace dentro de WSL (o en tu Linux), en este orden.

1. **systemd.** Comprueba con `ps -p 1 -o comm=`. Si no pone `systemd`, añade
   esto a `/etc/wsl.conf` (con `sudo`):

   ```ini
   [boot]
   systemd=true
   ```

   Después, en PowerShell, `wsl --shutdown`. **Cierra todo lo que corra en WSL,
   agentes incluidos.** Al volver, abre herdr y la oficina.

2. **Tailscale**, en WSL y en el móvil, con la misma cuenta. El de Windows no
   sirve: WSL tiene su propia red.

   ```bash
   curl -fsSL https://tailscale.com/install.sh | sh
   sudo tailscale up
   tailscale ip -4          # la dirección que pondrás en la app
   ```

3. **Servidor SSH**, solo con clave:

   ```bash
   sudo apt-get install -y openssh-server
   printf 'PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin no\n' |
     sudo tee /etc/ssh/sshd_config.d/00-solo-clave.conf
   sudo systemctl enable ssh && sudo systemctl restart ssh
   ```

   Pega la clave **pública** que te dé la app en `~/.ssh/authorized_keys`:

   ```bash
   mkdir -p ~/.ssh && chmod 700 ~/.ssh
   nano ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys
   ```

4. **herdr-core**, la parte con la que habla la app, y encender el puente:

   ```bash
   curl -fsSL https://releases.herdr.dev/core/install.sh | sh
   sudo loginctl enable-linger "$USER"    # sigue vivo al cerrar la sesión SSH
   sb phone on
   sb phone status
   ```

   También desde el panel: `Alt+d`, `,` (Setup), «Phone: herdr-core» y luego
   «Phone app».

5. **En la app**, añade el equipo con tu usuario de WSL y la dirección del
   paso 2. Deben salir `office`, `god` y los demás.

El PC tiene que estar encendido, sin suspenderse, y con WSL abierto.

## Si no sale nada

- `sb phone status` debe decir `on` y listar las entradas.
- La oficina tiene que estar abierta en el PC (`Alt+u`).
- `env -u XDG_RUNTIME_DIR herdr-core ls` enseña lo que verá la app. Sin ese
  `env -u`, en WSL se mira otro sitio y sale vacío.
- Si activaste systemd con el puente ya encendido: `sb phone off`, espera unos
  segundos y `sb phone on`.

## Quitarlo

`sb phone off`. Los agentes siguen. Para cerrar también la entrada por SSH:
`sudo systemctl disable --now ssh`.

## Qué está probado

`scripts/e2e-phone.sh` lo recorre con herdr-core 0.1.23, agentes falsos y una
terminal de 46×30: estados, pantalla, escribir, tamaños y la lista `office`.
**No está probado** con la app en un móvil de verdad, ni los pasos 1 a 3, ni
las notificaciones con la app cerrada.
