# Guía para agentes de IA

DeployDeck tiene comandos que ejecutan el mismo flujo que la TUI sin terminal: las elecciones entran como flags, el comando nunca pregunta y termina con un resultado en JSON y un código de salida. Esta guía es para el agente que los ejecuta y para quien lo configura. Con ella se puede llevar una promoción hasta la PR sin leer nada más.

Los nombres de campos, estados, pantallas y acciones están en inglés y son estables. Los textos de `holdReason`, las etiquetas de `steps`, los `warnings` y algunos mensajes de error son los de la TUI y están en español: léelos como texto para mostrar y decide siempre por `status`, `screen`, `allowedActions` y `requires`.

## Comandos

| Comando | Qué hace | Efectos |
| --- | --- | --- |
| `deploydeck plan --ticket T --target B [--source S] [--commits a,b]` | Arma el plan: commits, rama de promoción, org, avisos | Ninguno |
| `deploydeck promote --ticket T --target B [--source S] [--commits a,b] --yes` | Ejecuta la promoción hasta la PR | Rama, cherry-picks, delta, validación CheckOnly, push, PR |
| `deploydeck resume --run ID [--action A] [--confirm-recreate] [--allow-unvalidated]` | Retoma un run detenido y toma una decisión | Los de la acción |
| `deploydeck delta --base B` | Genera el delta de lo que está en `HEAD` contra `origin/B` | Ficheros locales y un run |
| `deploydeck validate --manifest P --target B` | Valida un `package.xml` contra el sandbox de `B` (CheckOnly) y espera el resultado | Un job de validación y un run |
| `deploydeck runs list` | Lista los runs locales, del más nuevo al más viejo | Ninguno |
| `deploydeck runs show ID` | Un run: registro, commits y último reporte | Ninguno |
| `deploydeck doctor --json` | Prerequisitos | Ninguno |
| `deploydeck release status [TICKET] --json` | Tablero de release | Ninguno |

Todos aceptan `--json`. Úsalo siempre: el resultado, errores incluidos, es un único documento JSON en la salida estándar y nada más. También lo son los errores de un flag desconocido o de un argumento de más o de menos (`plan extra --json`, `runs show --json`). Sin `--json` se imprime una forma legible y los errores van a la salida de error.

Ejecuta los comandos desde el directorio del proyecto (donde está `deploydeck.yaml`).

## Antes de empezar

1. `git fetch`. `plan`, `promote` y `delta` leen las referencias remotas (`origin/<rama>`) tal como están; `plan` y `delta` no hacen fetch.
2. Árbol de trabajo limpio. Con cambios sin confirmar en ficheros versionados los comandos fallan con `blocking prerequisites: working tree: …`.
3. `deploydeck doctor --json` con `"blocking": false`. Si hay un chequeo con `"status": "blocking"`, su `fixCommand` dice cómo arreglarlo.
4. El destino tiene que estar en modo automático (`automation.mode: auto`, el valor por defecto). `promote --yes` y `resume --action` rechazan un destino manual.

## El ciclo

```
plan                         → revisa commits, rama y avisos
promote --yes                → lee status y el código de salida
  delivered (0)              → fin: prUrl
  delivered_without_pr (4)   → fin: rama pusheada, sin PR (compareUrl)
  validation_failed (3)      → fin: mira el reporte con runs show
  held (2)                   → lee screen, holdReason, allowedActions y requires
      decide, actúa en el repositorio si hace falta
      resume --run <runId> --action <acción>   → vuelve a leer status
  error (1)                  → lee error; nada más que hacer con ese comando
```

`--yes` es la confirmación del plan y el consentimiento para el push y para la PR. Sin `--yes`, `promote` es `plan`.

Toma siempre `runId` de la última respuesta: después de `reuse` puede ser el id del run anterior de la rama y no el que traía la parada.

### Ejemplo de `plan`

```sh
deploydeck plan --ticket PROJ-1 --target UAT --json
```

```json
{
  "status": "planned",
  "ticket": "PROJ-1",
  "target": "UAT",
  "org": "UAT_SBX",
  "promotionBranch": "deploy/PROJ-1-to-UAT",
  "commits": [
    {
      "sha": "8ed4a83673f9e6b80fb5bab0204200d7b3a87060",
      "shortSha": "8ed4a83",
      "subject": "PROJ-1 add A"
    },
    {
      "sha": "9b60e5393d9a01e90f2dc2883bfcb47f53993c85",
      "shortSha": "9b60e53",
      "subject": "PROJ-1 add B"
    }
  ],
  "screen": "plan_preview"
}
```

Sin `--commits` el plan toma los commits que la pantalla de selección preselecciona: los que no son merges ni están ya aplicados en el destino. `--commits` acepta SHAs completos o prefijos únicos. `--source` solo hace falta cuando varias ramas llevan el ticket; el error las lista.

## Estados y códigos de salida

| `status` | Código | Significa |
| --- | --- | --- |
| `planned` | 0 | El plan está armado; no se cambió nada |
| `delivered` | 0 | La PR existe (`prUrl`). En `delta`: el package se generó. En `validate`: la validación terminó bien |
| `held` | 2 | El flujo espera una decisión |
| `validation_failed` | 3 | La validación falló, o se agotó la espera del job |
| `canceled` | 3 | La validación fue cancelada |
| `aborted` | 3 | El cherry-pick se abortó, o se abandonó una colisión de rama |
| `delivered_without_pr` | 4 | La rama se pusheó y `gh` no está autenticado: no hay PR |
| `error` | 1 | El comando no pudo hacer lo pedido; `error` dice por qué |

`runs list`, `runs show`, `doctor` y `release status` salen con 0, o con 1 si fallan (`doctor` también con 1 cuando hay un bloqueo).

## Paradas

Cuando `status` es `held`, `screen` dice dónde se detuvo el run y `allowedActions` qué acepta `resume`. Cualquier otra acción es un error que lista las permitidas y no cambia nada.

`requires` lista los flags sin los que una de esas acciones se rechaza: `["--confirm-recreate"]` en `branch_collision` (lo exige `recreate`; `reuse` y `abort` no) y `["--allow-unvalidated"]` en el push de un run que no validó nada (lo exige `continue`). En cualquier otra parada el campo no aparece.

| `screen` | Se detiene cuando | `holdReason` | `allowedActions` |
| --- | --- | --- | --- |
| `branch_collision` | la rama de promoción ya existe, en local o en origin | `la rama de promoción ya existe` | `reuse`, `recreate`, `abort` |
| `cherry_pick_conflict` | un cherry-pick tiene conflictos | `el cherry-pick tiene conflictos` | `continue`, `abort` |
| `pick_verification` | el cherry-pick no terminó limpio | `el cherry-pick no terminó limpiamente` | `continue` (se rechaza) |
| `pick_verification` | la promoción es parcial | `la promoción es parcial: revisa los ficheros marcados` | `continue` |
| `delta_generation` | falló la generación del delta | `la generación del delta falló` | ninguna |
| `package_review` | el package está vacío | `el package está vacío` | `override` |
| `package_review` | hay tipos sensibles | `el package incluye tipos sensibles` | `continue` |
| `package_review` | hay cambios destructivos | `el package incluye cambios destructivos` | `continue` |
| `code_analyzer` | aumentaron las violaciones (`origin > target`) | `Code Analyzer detectó nuevas violaciones` | ninguna (el JSON incluye `codeAnalyzer` con `increased` y `violations`) |
| `code_analyzer` | falló `sf code-analyzer run` | `Code Analyzer falló` | ninguna |
| `profile_guard` | cambiaron permisos en `*.profile-meta.xml` | `se detectaron cambios de permisos en perfiles` | `continue` (el JSON incluye `profileGuard`) |
| `profile_guard` | no se pudieron analizar los perfiles | `no se pudieron analizar los perfiles` | `continue` |
| `queue_review` | falló la consulta de la cola | `no se pudo consultar la cola de deploys` | `continue` |
| `validation_start` | la validación no pudo iniciarse | `la validación no pudo iniciarse` | ninguna |
| `succeeded` | la validación no terminó en `Succeeded` (por ejemplo `SucceededPartial`) | `la validación no terminó en Succeeded` | `continue` |
| `push_preparation` | el push falló | `el push falló` | `continue` |
| `push_preparation` | el run no validó nada (rama reutilizada sin nada nuevo) | `esta corrida no tiene una validación exitosa` | `continue` (exige `--allow-unvalidated`) |
| `push_preparation` | falló la creación de la PR | `la creación del PR falló` | `continue` |
| el punto configurado | la pantalla está en `automation.stops` | `parada configurada en automation.stops` | `continue` (`override` si el package está vacío) |

Otros dos textos de `holdReason`: `run reanudado: confirma para continuar` (un run retomado que no tiene ningún bloqueo en su pantalla) y `el flujo espera una confirmación` (un run que no es automático).

El motivo de una parada es el mismo en el comando que la encontró y en cualquier `resume` posterior: si la pantalla tiene un bloqueo propio (push fallido, creación de la PR fallida, consulta de cola fallida, package vacío, run sin validación exitosa), `holdReason` es ese bloqueo y no el texto de run reanudado. Un push o una PR fallidos se recuerdan en el run hasta que el reintento sale bien.

Qué hace cada acción:

| Acción | En | Hace |
| --- | --- | --- |
| `continue` | `cherry_pick_conflict` | Continúa el cherry-pick. Se rechaza mientras queden ficheros sin resolver o con marcas de conflicto |
| `continue` | `pick_verification` | Genera el delta |
| `continue` | `package_review` | Confirma el package y ejecuta Code Analyzer (o consulta la cola si está desactivado) |
| `continue` | `code_analyzer` | Consulta la cola o revisa permisos de perfiles (solo disponible cuando no hay regresiones ni error) |
| `continue` | `profile_guard` | Consulta la cola (advertencia: siempre permite continuar) |
| `continue` | `queue_review` | **Inicia la validación**, también si la consulta de la cola falló |
| `continue` | `succeeded` | Pasa al push; en un run automático el push y la PR siguen solos |
| `continue` | `push_preparation`, sin push | **Hace el push**. Si el run no validó nada exige `--allow-unvalidated` |
| `continue` | `push_preparation`, con push | Crea la PR. Solo se ofrece con `gh` autenticado |
| `override` | `package_review` con package vacío | Acepta validar un package vacío. Solo eso: el run sigue solo o vuelve a detenerse con `continue` |
| `reuse` | `branch_collision` | Reutiliza la rama y aplica solo los commits que le faltan |
| `recreate` | `branch_collision` | Borra la rama en local y en origin (eso cierra su PR) y la crea de nuevo. Exige `--confirm-recreate` |
| `abort` | `cherry_pick_conflict` | Aborta el cherry-pick y termina el run. La rama de promoción queda creada |
| `abort` | `branch_collision` | Abandona la promoción. La rama y su PR no se tocan y el run desaparece |

Después de una acción, un run automático sigue solo hasta la PR o hasta la siguiente parada. No existe `abort` después de los cherry-picks: un run que nadie retoma se queda donde está.

`resume --run ID` sin `--action` no decide nada: reconstruye la pantalla del run e imprime su resultado y sus acciones. No hace push, no crea ni comenta PRs y no inicia validaciones. Sí toca el repositorio local: deja la rama de promoción en checkout y vuelve a ejecutar los pasos que reconstruyen la pantalla (regenera el delta, vuelve a consultar la cola o lee el reporte del job). El reporte se lee sin guardar otra copia: el directorio del run queda con los mismos ficheros.

Un run cuyo comando se cortó mientras la validación corría (su job sigue en Salesforce) también se retoma con `resume --run ID`: el comando espera el resultado del job y se detiene en la pantalla del resultado. Si la validación terminó bien, la respuesta es `held` en `succeeded` con `continue`; el push y la PR solo ocurren con `--action continue`. Si la rama de promoción cambió desde que se lanzó la validación, se rechaza como cualquier otro `resume`.

No hay acción de reintento. Para `delta_generation` y `validation_start`, corrige la causa (`error` la dice) y ejecuta `resume --run ID`: el run se reconstruye hasta el package o hasta la cola, y desde ahí `continue`. Para una consulta de cola fallida, `resume --run ID` sin acción repite la consulta.

### Colisión de rama

```sh
deploydeck promote --ticket PROJ-1 --target UAT --yes --json   # código 2
```

```json
{
  "status": "held",
  "ticket": "PROJ-1",
  "target": "UAT",
  "org": "UAT_SBX",
  "promotionBranch": "deploy/PROJ-1-to-UAT",
  "screen": "branch_collision",
  "holdReason": "la rama de promoción ya existe",
  "allowedActions": ["reuse", "recreate", "abort"],
  "requires": ["--confirm-recreate"],
  "runId": "PROJ-1-to-UAT-20261201205521",
  "branch": "main"
}
```

(Se omiten `commits` y `steps`.) La rama `deploy/PROJ-1-to-UAT` es de una promoción anterior del mismo ticket al mismo destino. Elige:

```sh
# Añadir a la rama existente los commits que le faltan
deploydeck resume --run PROJ-1-to-UAT-20261201205521 --action reuse --json

# Empezar de cero: borra la rama y cierra su PR
deploydeck resume --run PROJ-1-to-UAT-20261201205521 --action recreate --confirm-recreate --json

# Dejarlo: no se toca nada
deploydeck resume --run PROJ-1-to-UAT-20261201205521 --action abort --json   # aborted, código 3
```

Sin `--confirm-recreate`, `recreate` falla con `action "recreate" deletes the branch deploy/PROJ-1-to-UAT and closes its PR: confirm it with --confirm-recreate`. `recreate` funciona también cuando el repositorio está en la rama que hay que borrar (donde lo deja un run detenido): antes de borrarla vuelve a la rama en la que empezó ese run. No funciona si el repositorio quedó en esa rama por otra vía (un run interrumpido antes de su primera parada, o un `git checkout` manual): falla con `cannot delete branch … used by worktree` sin cambiar nada; cambia de rama y repite el comando.

Si `reuse` no encuentra nada nuevo que aplicar, el run pasa directo al push y se detiene sin haber validado nada:

```json
{
  "status": "held",
  "screen": "push_preparation",
  "holdReason": "esta corrida no tiene una validación exitosa",
  "allowedActions": ["continue"],
  "requires": ["--allow-unvalidated"],
  "runId": "PROJ-1-to-UAT-20261201101500",
  "branch": "deploy/PROJ-1-to-UAT"
}
```

(Abreviado.) `continue` ahí pushea una rama que este run no validó, y por eso exige su propio flag: sin `--allow-unvalidated` falla con `action "continue" pushes the branch deploy/PROJ-1-to-UAT, which this run did not validate: confirm it with --allow-unvalidated` y no cambia nada.

```sh
deploydeck resume --run PROJ-1-to-UAT-20261201101500 --action continue --allow-unvalidated --json
```

Si la rama ya tenía un run anterior, ese run es el que continúa: el `runId` de la respuesta es el suyo, el registro de la colisión desaparece y la rama se entrega una sola vez. La validación de ese run anterior no cuenta como validación de este: el flag se exige igual. Si no había run anterior (la rama se armó a mano), el run es el de la colisión.

### Conflicto, resuelto en el repositorio

```json
{
  "status": "held",
  "ticket": "PROJ-1",
  "target": "UAT",
  "org": "UAT_SBX",
  "promotionBranch": "deploy/PROJ-1-to-UAT",
  "screen": "cherry_pick_conflict",
  "holdReason": "el cherry-pick tiene conflictos",
  "allowedActions": ["continue", "abort"],
  "conflictedFiles": ["a.cls"],
  "runId": "PROJ-1-to-UAT-20261201205339",
  "branch": "deploy/PROJ-1-to-UAT"
}
```

El repositorio queda en la rama de promoción con el cherry-pick a medias.

1. Edita cada fichero de `conflictedFiles` y quita las marcas de conflicto.
2. `git add <fichero>` por cada uno. No hagas `git commit` ni `git cherry-pick --continue`.
3. `deploydeck resume --run PROJ-1-to-UAT-20261201205339 --action continue --json`

No toques ningún otro fichero. Con cambios fuera de los ficheros del commit que se está aplicando, el comando falla con `uncommitted changes outside the cherry-pick in progress: <ficheros>; commit, stash or discard them first`. Si queda algo sin resolver falla con `action "continue" was refused: continuar está deshabilitado: resuelve todos los conflictos primero` y el run sigue igual. El siguiente commit puede traer otro conflicto: la respuesta vuelve a ser `held` en `cherry_pick_conflict` con otros `conflictedFiles`.

Para abandonar: `--action abort` (estado `aborted`, código 3). El repositorio vuelve a la rama en la que estaba y la rama de promoción queda creada, así que la próxima promoción del mismo ticket y destino se detiene en `branch_collision`.

### Promoción parcial

```json
{
  "status": "held",
  "screen": "pick_verification",
  "holdReason": "la promoción es parcial: revisa los ficheros marcados",
  "allowedActions": ["continue"],
  "warnings": [
    "force-app/main/default/classes/Foo.cls: partial promotion — final content differs from the selected source commit"
  ],
  "runId": "PROJ-1-to-UAT-20261201101500",
  "branch": "deploy/PROJ-1-to-UAT"
}
```

(Abreviado.) El contenido final de esos ficheros en la rama de promoción no es el de los commits seleccionados; lo habitual es que falte un commit intermedio o que un conflicto se resolviera distinto. `spurious promotion` marca un fichero que cambió en la rama sin estar en los commits seleccionados. `continue` sigue adelante con la rama tal como está. Si no es lo que se quería, no continúes: empieza otra promoción con los commits correctos y responde a la colisión con `recreate --confirm-recreate`.

### Package vacío

```json
{
  "status": "held",
  "screen": "package_review",
  "holdReason": "el package está vacío",
  "allowedActions": ["override"],
  "runId": "PROJ-1-to-UAT-20261201101500",
  "branch": "deploy/PROJ-1-to-UAT"
}
```

(Abreviado.) El delta no tiene ningún componente. La causa más frecuente es `delta.sourceDirs` mal configurado, o commits que no tocan metadata. `override` acepta validar el package vacío; no confirma nada más. Si el run vuelve `held` en `package_review` con `continue`, hay además una parada configurada.

### Parada de cola

Con `queue` en `automation.stops` el run espera siempre en la cola de deploys:

```json
{
  "status": "held",
  "screen": "queue_review",
  "holdReason": "parada configurada en automation.stops",
  "allowedActions": ["continue"],
  "runId": "PROJ-1-to-UAT-20261201101500",
  "branch": "deploy/PROJ-1-to-UAT"
}
```

(Abreviado.) `continue` inicia la validación. Si la consulta falló, el motivo es `no se pudo consultar la cola de deploys`, `error` trae el fallo de `sf` y el paso `cola de deploys` sale como `failed`; `continue` inicia la validación igualmente, sin haber visto la cola. Para repetir la consulta: `resume --run ID --json` sin acción.

### Validación fallida

```json
{
  "status": "validation_failed",
  "ticket": "PROJ-1",
  "target": "UAT",
  "org": "UAT_SBX",
  "promotionBranch": "deploy/PROJ-1-to-UAT",
  "screen": "failed",
  "runId": "PROJ-1-to-UAT-20261201101500",
  "jobId": "0Af000000000001AAA",
  "reportPath": "/repo/.deploydeck/runs/PROJ-1-to-UAT-20261201101500/report-004.json",
  "branch": "main"
}
```

(Abreviado; código 3.) No acepta ninguna acción y el repositorio vuelve a la rama en la que estaba. El detalle está en el run:

```sh
deploydeck runs show PROJ-1-to-UAT-20261201101500 --json
```

`report.componentFailures` y `report.testFailures` dicen qué falló (ver [Resumen de validación](#resumen-de-validación)). Corrige en la rama origen, `git fetch` y promociona de nuevo: la rama de promoción sigue existiendo, así que el run se detiene en `branch_collision`; `reuse` añade los commits nuevos y valida otra vez.

Si la espera del job se agotó, el estado también es `validation_failed` pero el job puede seguir corriendo en Salesforce: `promote` del mismo ticket y destino responde `run <id> … is in flight` y `resume --run <id>` vuelve a esperar el resultado y se detiene en él.

## Lo que un agente no puede hacer

- **Desplegar.** El quick deploy no tiene comando ni acción.
- **Confirmaciones tecleadas** (`DESPLEGAR`, `CANCELAR`, `BORRAR`): cancelar una validación y borrar la rama de un run solo se hacen en la TUI.
- **Promocionar a un destino manual ni decidir sobre él.** `promote --yes` falla con `target "<B>" is manual (automation.mode); promote it from the TUI or set it to auto`. `resume --action` falla con el mismo mensaje, sin cambiar nada, si el destino del run pasó a manual después de la parada; `resume` sin `--action` sigue imprimiendo el run.
- **Retomar un run suelto.** `resume` de un run de `delta` o de `validate` falla con `run <id> is a standalone <mode> run; it cannot be resumed`.
- **Re-promocionar al siguiente entorno** o limpiar ramas: son pantallas de la TUI.

Lo que exige un flag propio:

| Flag | Para |
| --- | --- |
| `--yes` en `promote` | Confirmar el plan. Autoriza la rama, la validación, el push y la PR |
| `--confirm-recreate` en `resume` | `--action recreate`, que borra la rama y cierra su PR |
| `--allow-unvalidated` en `resume` | `--action continue` en el push de un run sin validación exitosa (rama reutilizada sin nada nuevo) |

El resultado de una parada nombra el flag que hace falta en `requires`.

Para quien configura el agente: `continue` no comprueba nada más que lo que comprueba la tecla de la TUI. Un agente puede continuar una promoción parcial, un package con cambios destructivos o una validación `SucceededPartial`, y con `--allow-unvalidated` el push de una rama que el run no validó. Si alguna de esas decisiones debe tomarla una persona, dilo en las instrucciones del agente o pon el destino en `mode: manual`.

## Reglas prácticas

- **`git fetch` primero.** El plan se arma con lo que haya en `origin/<rama>`.
- **Un comando a la vez por repositorio.** `plan`, `promote`, `resume`, `delta` y `validate` toman `.deploydeck/lock`; el segundo falla con `blocking prerequisites: instance lock: prereq: another instance is active: <proceso> (pid <n>)`. Una TUI abierta en el repositorio también lo tiene tomado. No se espera: reintenta cuando el otro termine.
- **Mientras un run está detenido, el repositorio se queda en la rama de promoción** (salvo en `branch_collision`, donde no se llegó a cambiar de rama). No cambies de rama ni hagas commits en ella por tu cuenta. Cuando el run termina (`delivered`, `delivered_without_pr`, `validation_failed`, `canceled`, `aborted`) el comando vuelve a la rama en la que estaba el repositorio al empezar. `branch` dice en qué rama quedó.
- **No edites ficheros ajenos al conflicto** mientras lo resuelves, ni dejes cambios sin confirmar entre comandos.
- **No modifiques la rama de promoción entre una parada y su `resume`.** Si la rama ya no apunta al commit en el que el run la dejó, el `resume` se rechaza con `run <id> no longer matches branch <b>: the branch changed after this run stopped; start a new promotion`.
- **Una interrupción no deshace nada.** Con SIGINT el comando termina con `error` que empieza por `interrupted:` y, si el run ya existía, termina con `(run <id>)`; lo ya hecho queda hecho. `runs show` dice dónde quedó. Si se cortó durante la validación, `resume --run <id>` espera el resultado y se detiene en él.
- **`runs list --json`** encuentra los runs detenidos: son los que tienen `holdPoint`. Los runs con validación fallida o cancelada conservan `holdPoint` (`failed`, `canceled`) y no admiten ninguna acción, y un run interrumpido puede conservar el de su última parada; `resume --run <id>` sin `--action` dice qué admite cada uno.

## Límites conocidos

- **Un commit enmendado entre una parada y su `resume` se rechaza.** `git commit --amend` en la rama de promoción cambia el commit al que apunta, igual que un commit nuevo: `run <id> no longer matches branch <b>: …`. Empieza otra promoción.
- **Un fichero renombrado mientras se resuelve un conflicto se rechaza.** El nombre nuevo no es un fichero del commit que se está aplicando: `uncommitted changes outside the cherry-pick in progress: …`. Resuelve el conflicto sin renombrar.
- **Retomar un conflicto no compara la rama.** Es el único `resume` que no comprueba que la rama siga en el commit en el que el run la dejó. Lo que haya en ella se verifica y se valida antes de cualquier push.
- **Una consulta de cola fallida solo ofrece `continue`**, que inicia la validación sin haber visto la cola. Para repetir la consulta: `resume --run ID` sin acción.
- **Una espera agotada se informa como `validation_failed`** aunque el job pueda seguir corriendo en Salesforce. `resume --run ID` vuelve a esperarlo.
- **Interrupción fuera de la validación.** Un run cortado antes de su primera parada no se puede reanudar (`is not held`). Uno cortado después de una parada vuelve a esa parada, y `continue` repite desde ahí lo que ya se había hecho: otra validación y, si ya se había publicado, otro push.
- **Ambiente que pasó a manual.** `resume` sin `--action` sigue listando `allowedActions`, pero `resume --action` rechaza el run.
- **El registro es de confianza.** Los controles (`--allow-unvalidated`, el head de la rama) se apoyan en `run.json`. Un agente no debe editar los archivos de `.deploydeck/runs`.
- **Validación fallida.** Una rama cuya validación falló se puede publicar con tres decisiones explícitas: un segundo `promote --yes`, `reuse`, y `continue --allow-unvalidated`. No des `--allow-unvalidated` a un agente sin revisar el motivo de la parada.

## Referencia JSON

### Resultado de `plan`, `promote`, `resume`, `delta` y `validate`

Los campos vacíos se omiten.

| Campo | Tipo | Contenido |
| --- | --- | --- |
| `status` | string | Ver [Estados y códigos de salida](#estados-y-códigos-de-salida) |
| `ticket` | string | Ticket. En `delta` es el interno `standalone-<base>` |
| `target` | string | Rama destino. En `delta`, la rama base |
| `org` | string | Alias del sandbox |
| `promotionBranch` | string | Rama de promoción, o el nombre que tendrá |
| `commits` | array | `sha`, `shortSha`, `subject` |
| `warnings` | array de string | Avisos del plan y de la verificación |
| `steps` | array | `label` y `status` de los nueve pasos; ausente en `plan` y en los modos sueltos |
| `screen` | string | Pantalla en la que quedó el flujo |
| `holdReason` | string | Por qué espera (solo con `held`) |
| `allowedActions` | array de string | Acciones que acepta `resume` (solo con `held`) |
| `requires` | array de string | Flags de `resume` sin los que una acción permitida se rechaza: `--confirm-recreate` (para `recreate`) o `--allow-unvalidated` (para `continue`). Solo en `branch_collision` y en el push de un run sin validación exitosa |
| `conflictedFiles` | array de string | Ficheros en conflicto |
| `runId` | string | Id del run; es lo que recibe `resume --run` y `runs show` |
| `jobId` | string | Id del job de validación |
| `prUrl` | string | URL de la PR |
| `compareUrl` | string | URL de comparación de la rama pusheada |
| `reportPath` | string | Ruta del reporte de deploy guardado |
| `branch` | string | Rama en la que el comando dejó el repositorio |
| `error` | string | Error de la pantalla o motivo del fallo. Puede acompañar a `held` |
| `mode` | string | `delta` o `validate`; ausente en una promoción |
| `packageXmlPath` | string | `package.xml` generado (`delta`) o validado (`validate`) |
| `destructiveChangesPath` | string | `destructiveChanges.xml` del delta |
| `package` | objeto | Solo `delta`; ver abajo |
| `validation` | objeto | Solo `validate`; ver [Resumen de validación](#resumen-de-validación) |

Etiquetas de `steps`, en orden: `rama de promoción`, `cherry-picks`, `verificación`, `delta`, `package`, `cola de deploys`, `validación`, `push`, `PR`. Estados de un paso: `done`, `running`, `pending`, `held`, `failed`.

Valores de `screen` en los que puede quedar un comando: `plan_preview`, `branch_collision`, `cherry_pick_conflict`, `aborted`, `pick_verification`, `delta_generation`, `package_review`, `code_analyzer`, `profile_guard`, `queue_review`, `validation_start`, `succeeded`, `failed`, `canceled`, `push_preparation`, `error`. Un error que impide llegar al flujo (un flag, la configuración, un prerequisito, un rechazo) no trae `screen`.

`package`:

| Campo | Contenido |
| --- | --- |
| `types` | Tipos de metadata de `package.xml`: `name` y `members` (cantidad) |
| `destructiveTypes` | Lo mismo para `destructiveChanges.xml` |
| `sensitiveTypes` | Tipos sensibles presentes |
| `outsideSourceDirs` | Ficheros cambiados fuera de `delta.sourceDirs` |
| `empty` | `true` si `package.xml` no tiene ningún miembro |

`delta` termina en `delivered` aunque el package esté vacío: mira `package.empty`.

### Resumen de validación

Es `validation` en `validate` y `report` en `runs show`.

| Campo | Contenido |
| --- | --- |
| `status` | Estado del job como lo nombra Salesforce (`Succeeded`, `SucceededPartial`, `Failed`, `Canceled`, …) |
| `summary` | Veredicto en una línea |
| `hint` | Explicación adicional, cuando la hay |
| `componentsTotal`, `componentsDeployed`, `componentErrors` | Contadores de componentes |
| `testsTotal`, `testsCompleted`, `testErrors` | Contadores de tests |
| `componentFailures` | `component`, `type`, `message`, `file`, `line`, `column`, `problemType` (`Error` o `Warning`) |
| `testFailures` | `class`, `method`, `message`, `stackTrace` (primer marco) |
| `coverageWarnings` | `name` (vacío: toda la org) y `message` |
| `errorMessage`, `errorStatusCode` | Error de la org |
| `canceledBy` | Quién canceló el job |
| `timedOut` | `true` si se agotó la espera antes de que el job terminara |

En `validate`, `delivered` incluye `SucceededPartial`: comprueba `validation.status`.

### `runs list` y `runs show`

`runs list --json` devuelve `{"runs": [...]}`; `runs show ID --json` devuelve un run.

| Campo | Contenido |
| --- | --- |
| `id` | Id del run |
| `ticket`, `target`, `org` | Ticket, rama destino y alias del sandbox |
| `mode` | `promotion`, `delta` o `validate` |
| `status` | Último estado conocido del job de validación, como lo nombra Salesforce. No es el `status` del resultado de un comando |
| `phase` | Etapa del flujo: `cherry-pick`, `git-conflict`, `validating`, `done`, `aborted` |
| `holdPoint` | Pantalla en la que espera un run detenido (los valores de `screen`) |
| `jobId`, `prUrl` | Job de validación y PR |
| `createdAt`, `updatedAt` | Fechas en UTC |
| `auto` | `true` si el run se lanzó en automático |
| `commits` | Solo `runs show`: `sha` y `subject` |
| `reportPath`, `report` | Solo `runs show`: último reporte guardado que se puede leer y su resumen |

Si fallan, con `--json` imprimen `{"error": "<mensaje>"}` y salen con 1.

### `doctor --json`

```json
{
  "blocking": true,
  "checks": [
    { "name": "git version", "status": "OK", "detail": "git 2.50.1" },
    {
      "name": "sandbox alias (UAT)",
      "status": "blocking",
      "detail": "Salesforce alias \"UAT_SBX\" (branch \"UAT\") was not found via sf org list --json",
      "fixCommand": "sf org login web --alias UAT_SBX"
    }
  ]
}
```

(Abreviado.) `status` de cada chequeo: `OK`, `warning` o `blocking`. `blocking` arriba es `true` si alguno bloquea, y entonces el código de salida es 1.

### `release status --json`

Sin `TICKET`, el tablero:

| Campo | Contenido |
| --- | --- |
| `window` | `start`; `source` (`--since`, `release.window`, `previous-release` o `default`) y `value` |
| `lastFetch` | Fecha del último fetch; ausente si no se conoce |
| `releaseBranch` | Solo con `--release` |
| `environments` | Ramas de entorno, en orden |
| `jira` | Ausente si Jira no participa. `available`; `unavailable` (motivo) o `host` y `nextRelease` (`name`, `date`, `daysLeft`) |
| `stories` | Las filas del tablero; las que están en producción solo con `--all` |
| `summary` | `candidates`, `inProgress`, `inRelease`, `noTicket`, `inProduction`; cuenta todas las historias |

Cada historia: `key`, `ticket`, `state` (`candidate`, `in_progress`, `in_release`, `no_ticket`, `in_production`), `branch`, `merged` (entorno → booleano), `inRelease` (solo con `--release`), `inProduction`, `missing` (entornos que le faltan a una historia en curso), `base` (`status`: `matches`, `differs`, `missing`, `unknown`; `unmatched`; `total`), `note` y `jira` (`status`, `warning`).

Con `TICKET`: `releaseBranch`, `environments` y `story`, que añade `merges` (`environment`, `branch`, `pr`, `date`, `sha`) y, en `jira`, `summary` y `fixVersions`.

Si falla, imprime `{"error": "release status: <mensaje>"}` y sale con 1.

## Errores frecuentes

| `error` | Qué hacer |
| --- | --- |
| `required flag --ticket not set` (o `--target`, `--run`, `--base`, `--manifest`) | Falta un flag obligatorio |
| `unknown target "<B>"; valid targets: <lista>` | Usa uno de la lista |
| `several source branches match ticket <T>: <a>, <b>; choose one with --source` | Repite con `--source` |
| `commit "<ref>" is not among the commits found for ticket <T>` | El SHA no es del ticket o falta `git fetch` |
| `commit "<ref>" cannot be selected: <motivo>` | Es un merge o ya está aplicado en el destino |
| `blocking prerequisites: <chequeo>: <detalle>` | `deploydeck doctor --json` y arregla el chequeo |
| `run <id> … is in flight; resume it with …` | Ya hay un run de ese ticket y destino a medias: `resume` |
| `a cherry-pick is in progress in the repository; resume or abort its run first` | Hay un conflicto de otro run pendiente: `runs list --json` |
| `run <id> is not held: there is nothing to resume` | El run terminó (entregado o abortado), o se interrumpió antes de llegar a su primera parada; en ese caso vuelve a lanzar `promote` y decide sobre la colisión de rama |
| `run <id> is a standalone <mode> run; it cannot be resumed` | Es un run de `delta` o de `validate`: no se retoma; ejecuta el comando otra vez |
| `target "<B>" is manual (automation.mode); promote it from the TUI or set it to auto` | El destino es manual: `promote --yes` y `resume --action` no deciden sobre él |
| `action "continue" pushes the branch <b>, which this run did not validate: confirm it with --allow-unvalidated` | El run no validó nada: repite con `--allow-unvalidated` si de verdad quieres pushear esa rama |
| `action "recreate" deletes the branch <b> and closes its PR: confirm it with --confirm-recreate` | Repite con `--confirm-recreate` |
| `run <id> no longer matches branch <b>: the branch changed after this run stopped; start a new promotion` | La rama cambió desde la parada o desde que se lanzó la validación: empieza otra promoción |
| `action "<A>" is not allowed on the <screen> screen; allowed actions: <lista>` | Usa una de la lista |
| `action "<A>" is not allowed: the <screen> screen accepts no action` | Esa pantalla no acepta acciones |
| `unknown action "<A>"; actions: continue, abort, reuse, recreate, override` | La acción no existe |
| `run <id> cannot be resumed: branch <b> no longer exists` | La rama de promoción se borró: empieza otra promoción |
| `no se puede reanudar el run <id>: <motivo>` | El reporte del job no se pudo leer, o hay cambios sin confirmar |
| `interrupted: …` | El comando se interrumpió; `runs show` dice dónde quedó el run |
