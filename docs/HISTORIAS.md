# Historias De Usuario - DeployDeck

## Convenciones

- ID de historia: `HU-XXX`.
- Prioridad: `Alta`, `Media`, `Baja`.
- Tipo: `Producto`, `Tecnica`, `Operativa`.
- Criterios de aceptacion escritos en formato verificable.
- Las tareas tecnicas no implican implementacion final de UI salvo que se indique.

## HU-001 - Validar Prerequisitos Locales

Prioridad: Alta  
Tipo: Operativa  
Fase: MVP Git

### Historia

Como desarrollador Salesforce, quiero que DeployDeck valide mi entorno local al iniciar para evitar fallos a mitad del flujo de promocion.

### Objetivo

Detectar de forma temprana si el usuario puede ejecutar el flujo completo: Git, Salesforce CLI, plugin `sfdx-git-delta`, remoto `origin`, ramas configuradas, alias Salesforce y working tree limpio.

### Tareas

- Crear modulo `internal/prereq` o implementar dentro de `internal/app` usando servicios de `internal/git`, `internal/salesforce` y `internal/delta`.
- Implementar wrapper comun en `internal/exec` para ejecutar comandos externos.
- Validar existencia de binarios: `git`, `sf`.
- Validar plugin `sfdx-git-delta` mediante `sf plugins --json` o salida equivalente si JSON no esta disponible.
- Validar que el directorio actual pertenece a un repo Git.
- Validar remoto `origin`.
- Validar working tree limpio.
- Validar ramas destino configuradas local o remotamente.
- Validar alias Salesforce configurados mediante `sf org list --json`.
- Validar versiones minimas de `git`, `sf` y `sfdx-git-delta` segun `minVersions` de configuracion.
- Validar que `.deploydeck/` esta en el `.gitignore` del repo (bloqueante: ahi se generan manifests y runs).
- Adquirir lock de instancia unica (`.deploydeck/lock`); bloquear si otra instancia esta activa sobre el repo.
- Detectar hooks de Git del repo que puedan interferir (informativo).
- Detectar `gh` disponible y autenticado (informativo, no bloqueante: habilita crear PR desde la TUI en HU-014).
- Mostrar resultado por chequeo: OK, warning o error bloqueante.
- Permitir copiar o visualizar comandos sugeridos para corregir errores.
- Exponer los mismos chequeos como subcomando CLI `deploydeck doctor` con exit code distinto de cero si hay bloqueantes.

### Criterios De Aceptacion

- Dado un entorno correcto, cuando el usuario abre DeployDeck, entonces se muestra que todos los prerequisitos criticos estan OK.
- Dado que `git` no esta disponible, cuando se ejecuta el chequeo, entonces se bloquea el flujo y se muestra una accion correctiva.
- Dado que el working tree tiene cambios, cuando se intenta iniciar una promocion, entonces se bloquea la modificacion de ramas.
- Dado que falta el plugin `sfdx-git-delta`, cuando se valida el entorno, entonces se muestra el comando sugerido de instalacion.
- Dado que un alias Salesforce configurado no existe, cuando se valida el entorno, entonces se muestra el alias faltante y se bloquea la validacion contra esa sandbox.
- Dado que `.deploydeck/` no esta en `.gitignore`, cuando se valida el entorno, entonces se bloquea el flujo y se ofrece anadir la entrada.
- Dado que otra instancia de DeployDeck esta activa sobre el repo, cuando se intenta iniciar, entonces se bloquea con mensaje indicando el proceso propietario del lock.
- Dado que una version instalada no cumple el minimo configurado, cuando se valida el entorno, entonces se muestra la version actual, la requerida y el comando de actualizacion.

### Informacion Tecnica

Comandos base:

```bash
git rev-parse --is-inside-work-tree
git status --short --branch
git remote -v
git branch --all
sf --version
sf plugins
sf org list --json
```

Datos esperados:

```go
type PrereqCheck struct {
    Name        string
    Status      string
    Blocking    bool
    Detail      string
    FixCommand  string
}
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Doctor / Prerequisitos`.

### Test E2E

- Harness: repo git temporal + `exec` falso para `git --version`, `sf --version`, `sf plugins` y `sf org list`.
- Seed: repo con/sin remoto `origin`, `.gitignore` con/sin `.deploydeck/`, plugin `sfdx-git-delta` presente/ausente, versiones por debajo y por encima de `minVersions`, lock ya tomado.
- Asserta: cada `PrereqCheck` devuelve el `Status` esperado (OK/warning/bloqueante); el plugin ausente devuelve bloqueante con el `FixCommand` de instalacion y el alias inexistente nombra el alias faltante; la version por debajo de `minVersions` bloquea mostrando version actual, requerida y comando de actualizacion; el lock tomado bloquea indicando el proceso propietario; `deploydeck doctor` sale con exit code != 0 si hay bloqueantes.
- Variantes: `git` ausente, plugin `sfdx-git-delta` ausente, working tree sucio, alias inexistente, `.deploydeck/` no ignorado, otra instancia con el lock.
- En CI: si (exec falso; binarios reales cubiertos en integracion).

## HU-002 - Buscar Commits Por Ticket

Prioridad: Alta  
Tipo: Producto  
Fase: MVP Git

### Historia

Como desarrollador, quiero introducir un ticket o incidencia para encontrar automaticamente los commits y ramas relacionados.

### Objetivo

Reducir errores de seleccion manual buscando por mensaje de commit, nombre de rama y diferencias contra la rama destino.

### Tareas

- Crear funcion de busqueda por patron de ticket.
- Buscar commits con el ticket en el mensaje.
- Buscar ramas remotas y locales que contengan el ticket.
- Para cada rama candidata, calcular commits presentes en origen y ausentes en destino.
- Normalizar datos de commit: SHA, autor, fecha, mensaje, merge commit, ramas asociadas.
- Marcar commits ya presentes en destino por SHA y por equivalencia de contenido (`git cherry` / patch-id): en este flujo los cambios llegan a los ambientes via cherry-pick con SHA distinto.
- Forzar una unica rama origen por ejecucion: no se mezclan commits de ramas distintas.
- Para promociones entre ambientes (ej. `INT -> UAT`), sugerir por defecto como origen el ambiente anterior (lo validado en sandbox), no la rama feature.
- Ordenar resultados en orden topologico estable para cherry-pick.
- Avisar cuando la rama origen ya no exista y la busqueda dependa solo del grep de mensajes (los commits sin ticket en el mensaje seran invisibles).
- Avisar cuando el historial sugiera squash merges (equivalencia no detectable estaticamente).
- Manejar tickets sin resultados con pantalla accionable.

### Criterios De Aceptacion

- Dado un ticket existente en mensajes de commit, cuando el usuario busca, entonces se listan los commits relacionados.
- Dado un ticket existente en nombre de rama, cuando el usuario busca, entonces se muestran ramas candidatas.
- Dado un commit ya presente en destino por SHA, cuando aparece en resultados, entonces se marca como ya aplicado y no queda seleccionado por defecto.
- Dado un commit cuyo contenido ya fue cherry-pickeado a destino con otro SHA, cuando aparece en resultados, entonces se marca como equivalente ya aplicado (`git cherry`).
- Dado que hay commits en varias ramas candidatas, cuando el usuario continua, entonces debe elegir una unica rama origen para el run.
- Dado un merge commit, cuando aparece en resultados, entonces se identifica visualmente y aparece bloqueado.
- Dado un ticket sin resultados, cuando finaliza la busqueda, entonces la TUI muestra alternativas: busqueda manual, cambiar ticket o seleccionar rama origen.

### Informacion Tecnica

Comandos base:

```bash
git log --all --grep <ticket> --format='%H%x09%h%x09%an%x09%aI%x09%P%x09%s'
git branch --all --list '*<ticket>*'
git rev-list --reverse --topo-order origin/<target>..origin/<source>
git merge-base --is-ancestor <commit> origin/<target>
git cherry origin/<target> origin/<source>
git show <sha> | git patch-id --stable
```

Reglas:

- Un commit es merge si tiene mas de un parent.
- Un commit ya aplicado (por SHA o equivalencia) no debe seleccionarse por defecto.
- Un commit es equivalente-ya-aplicado si `git cherry` lo marca con `-`.
- El orden final debe ser topologico (`git rev-list --reverse --topo-order`): las fechas de autor no sobreviven fiablemente a rebases y amends, y un orden cronologico puede invertir el orden real de la rama.
- Si el repo usa squash merges, la equivalencia por contenido no es detectable estaticamente: documentar la limitacion y apoyarse en el manejo de pick vacio (HU-006). Ver DEC-001 en `docs/ARQUITECTURA.md`.

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Busqueda De Ticket` y `Seleccion De Commits`.

### Test E2E

- Harness: repo git temporal, sin org.
- Seed: `main` + rama destino `UAT` + dos ramas candidatas cuyo nombre contiene el ticket (`feature/<ticket>`, `hotfix/<ticket>`) con commits del ticket (fechas de autor invertidas respecto al orden topologico para que topo != cronologico); uno ya presente en `UAT` por SHA identico (mergeado con merge commit, no squash) y otro ya cherry-pickeado a `UAT` con otro SHA; un merge commit; un commit que menciona dos tickets.
- Asserta: se listan los commits del ticket y las ramas candidatas por nombre; el commit que menciona dos tickets se lista al buscar cualquiera de los dos; el ya presente por SHA se marca por `git merge-base --is-ancestor` y el equivalente por `git cherry`, y ninguno queda seleccionado por defecto; el merge aparece bloqueado; continuar con varias ramas candidatas exige elegir una unica rama origen; el orden es topologico estable.
- Variantes: rama origen inexistente (solo grep de mensajes), historial con squash (aviso), ticket sin resultados.
- En CI: si.

## HU-003 - Seleccionar Commits Manualmente

Prioridad: Alta  
Tipo: Producto  
Fase: MVP Git

### Historia

Como desarrollador, quiero seleccionar los commits exactos que se van a promocionar para controlar el alcance del despliegue.

### Objetivo

Evitar que se promocionen commits incorrectos, incompletos o ya presentes en la rama destino.

### Tareas

- Implementar lista seleccionable con soporte de teclado.
- Mostrar SHA corto, mensaje, autor, fecha y flags.
- Bloquear seleccion de commits ya presentes (por SHA o equivalencia) salvo override explicito futuro.
- Bloquear seleccion de merge commits: no soportados en MVP (su cherry-pick requiere `-m`).
- Calcular, por fichero tocado por la seleccion, los commits intermedios no seleccionados en `origin/<target>..<source>` que tocan el mismo fichero, y mostrar warning de dependencia (riesgo de promocion parcial).
- Avisar cuando un commit mencione otros tickets ademas del buscado.
- Mostrar resumen de cantidad seleccionada.
- Permitir reordenar commits solo en modo avanzado, mostrando advertencia: alterar el orden topologico aumenta el riesgo de conflictos, porque cada commit se escribio sobre el estado que dejo el anterior.
- Confirmar seleccion antes de pasar a creacion de rama.

### Criterios De Aceptacion

- Dado un listado de commits, cuando se renderiza la pantalla, entonces cada fila muestra datos suficientes para identificar el cambio.
- Dado un commit ya presente en destino, cuando el usuario intenta seleccionarlo, entonces la TUI impide la seleccion o muestra advertencia bloqueante.
- Dado un merge commit, cuando se muestra la lista, entonces aparece bloqueado y no es seleccionable.
- Dado que un fichero tocado por la seleccion tiene commits intermedios no seleccionados de otros tickets, cuando el usuario confirma, entonces se muestra warning de dependencia por fichero antes de continuar.
- Dado un commit que menciona varios tickets, cuando se muestra en la lista, entonces aparece con aviso de tickets adicionales.
- Dado que el usuario confirma sin seleccionar commits, entonces se bloquea el avance.
- Dado que el usuario confirma una seleccion valida, entonces se genera un `DeploymentPlan` preliminar.

### Informacion Tecnica

Modelo sugerido:

```go
type CommitSelectionItem struct {
    Commit    Commit
    Selected  bool
    Disabled  bool
    Reason    string
}
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Seleccion De Commits`.

### Test E2E

- Harness: repo git temporal, sin org.
- Seed: feature con un merge commit, un commit ya aplicado en destino (por SHA o equivalencia `git cherry`), un commit que menciona varios tickets, y una seleccion cuyo fichero tocado tiene un commit intermedio no seleccionado de otro ticket.
- Asserta: merge y ya-aplicados salen `Disabled` con `Reason`; el commit con varios tickets muestra aviso de tickets adicionales; se emite warning de dependencia por fichero; se bloquea el avance con seleccion vacia; se genera un `DeploymentPlan` preliminar.
- Variantes: reordenar en modo avanzado con warning.
- En CI: si.

## HU-004 - Seleccionar Destino Y Sandbox

Prioridad: Alta  
Tipo: Producto  
Fase: MVP Git

### Historia

Como desarrollador, quiero elegir la rama destino y sandbox asociada para preparar la promocion correcta.

### Objetivo

Alinear desde el inicio el target Git y el target Salesforce.

### Tareas

- Leer ramas destino desde configuracion YAML.
- Leer sandboxes y alias Salesforce desde configuracion YAML.
- Mostrar ramas destino soportadas: `INT`, `UAT`, `Release/*`, `main`, custom.
- Resolver sandbox para ramas `Release/*` mediante patron en configuracion; bloquear con mensaje accionable si una rama destino no tiene sandbox mapeada.
- Mostrar HEAD remoto de la rama destino.
- Mostrar sandbox asociada y test level configurado.
- Permitir rama custom validando que exista local o remota.
- Guardar seleccion en `DeploymentPlan`.

### Criterios De Aceptacion

- Dado que existen ramas configuradas, cuando el usuario selecciona destino, entonces se muestran con su sandbox asociada.
- Dado que la rama destino no existe, cuando el usuario intenta continuar, entonces se bloquea el flujo.
- Dado que la sandbox asociada no esta autenticada, cuando se selecciona el destino, entonces se muestra advertencia antes de validar.
- Dado que el usuario selecciona una rama `Release/*`, entonces la sandbox se resuelve por patron; si no hay mapeo, se bloquea con mensaje accionable.
- Dado que el usuario selecciona `main`, entonces la TUI muestra advertencia de entorno productivo.

### Informacion Tecnica

Config esperada:

```yaml
branches:
  integration: INT
  uat: UAT
  production: main

sandboxes:
  UAT:
    alias: UAT_SANDBOX
    testLevel: RunLocalTests
```

Comando base:

```bash
git rev-parse origin/<target>
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Seleccion De Destino`.

### Test E2E

- Harness: config YAML fixture + repo git temporal + `sf org list` falso.
- Seed: config con `INT`/`UAT`/`Release/*`/`main`; rama `Release/Julio2026` y `origin/UAT` en un HEAD conocido; una rama destino sin sandbox mapeada.
- Asserta: cada destino resuelve su alias y test level; `Release/*` resuelve por patron; el destino sin mapeo bloquea con mensaje accionable; se muestra el HEAD remoto (`git rev-parse origin/<target>`); `main` marca advertencia productiva; la seleccion (rama, alias, test level) queda en el `DeploymentPlan`.
- Variantes: rama destino inexistente, sandbox no autenticada (aviso).
- En CI: si.

## HU-005 - Crear Rama Temporal De Promocion

Prioridad: Alta  
Tipo: Operativa  
Fase: MVP Git

### Historia

Como desarrollador, quiero crear una rama temporal desde la rama destino para no modificar ramas protegidas directamente.

### Objetivo

Garantizar que la promocion se prepara sobre el estado actual del destino remoto.

### Tareas

- Ejecutar `git fetch origin` antes de crear rama.
- Generar nombre de rama con formato configurable.
- Validar que no se esta actualmente sobre rama protegida para modificarla directamente.
- Validar si la rama temporal ya existe local o remota.
- Ofrecer editar nombre antes de crear.
- Crear rama desde `origin/<target>`.
- Guardar rama creada en el `DeploymentPlan`.

### Criterios De Aceptacion

- Dado un target valido, cuando se crea la rama, entonces parte de `origin/<target>`.
- Dado que la rama temporal ya existe, cuando se intenta crear, entonces se pide accion al usuario.
- Dado que falla el fetch, cuando se crea rama, entonces el flujo se detiene sin cambiar de rama.
- Dado que la rama se crea correctamente, entonces el plan registra el nombre final.

### Informacion Tecnica

Comandos base:

```bash
git fetch origin
git checkout -b deploy/<ticket>-to-<target> origin/<target>
```

Nombre recomendado:

```text
deploy/{{ticket}}-to-{{target}}
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Preview Del Plan`.

### Test E2E

- Harness: repo git temporal con remoto bare local, sin org.
- Seed: `origin/UAT` con un HEAD inicial; tras el clon local, el remoto avanza `UAT` a un nuevo HEAD que solo un fetch trae; una rama `deploy/<ticket>-to-UAT` preexistente en `origin` para la colision remota.
- Asserta: `git fetch origin` corre antes de crear la rama; la rama `deploy/<ticket>-to-UAT` parte exactamente del HEAD de `origin/UAT` posterior al fetch (no del ref local desactualizado); el plan registra el nombre final.
- Variantes: rama temporal ya existente en local y en remoto (pide accion), usuario sobre rama protegida al iniciar (no se modifica directamente), fallo de fetch (no cambia de rama).
- En CI: si.

## HU-006 - Ejecutar Cherry-Pick Controlado

Prioridad: Alta  
Tipo: Operativa  
Fase: MVP Git

### Historia

Como desarrollador, quiero aplicar los commits seleccionados uno a uno para preparar la rama de promocion de forma controlada.

### Objetivo

Aplicar solo los commits seleccionados y detener el flujo ante conflictos sin ocultar el estado real de Git.

### Tareas

- Ejecutar cherry-picks secuencialmente en orden topologico.
- Registrar commit actual en el run local.
- Detener flujo si un cherry-pick falla.
- Detectar archivos en conflicto y clasificarlos: texto, binario, modify/delete.
- Modo espera con deteccion activa: releer el estado del repo periodicamente y actualizar la lista de conflictos en vivo; el usuario resuelve con su herramienta preferida (IDE, otra terminal) sin avisar a la TUI.
- Ofrecer atajos opcionales: abrir `$EDITOR` sobre el fichero conflictivo o lanzar `git mergetool`, cediendo la terminal (`tea.ExecProcess`) y recuperandola al salir.
- Habilitar "continuar" solo cuando la TUI confirme: cero paths sin mergear, resueltos staged (ofrecer stagear si falta) y sin marcadores de conflicto (`<<<<<<<`) en ficheros staged.
- Para conflictos modify/delete, ofrecer eleccion explicita: conservar (`git add`) o borrar (`git rm`).
- Reconciliar acciones externas: detectar si el usuario ejecuto `--continue`/`--abort` fuera de DeployDeck releyendo `CHERRY_PICK_HEAD` y `.git/sequencer`, y resincronizar el estado.
- Permitir salir de la TUI con el conflicto abierto: el run queda en `CherryPickConflict` y es reanudable (HU-013).
- Sugerir habilitar `git rerere`; si rerere auto-resuelve un conflicto, mostrarlo como "auto-resuelto con resolucion previa" y pedir confirmacion.
- Permitir continuar con `git cherry-pick --continue` tras resolucion (ejecucion no interactiva: `GIT_EDITOR=true`).
- Detectar cherry-pick vacio (cambio ya aplicado en destino con otro SHA) y ofrecer `git cherry-pick --skip` con mensaje claro.
- Ofrecer resolucion de conflictos en ficheros binarios (static resources) con `git checkout --theirs/--ours`.
- Permitir abortar con `git cherry-pick --abort`; si el abort ocurre a mitad de secuencia, ofrecer eliminar la rama temporal con picks parciales o conservarla marcada en el run.
- Al completar todos los picks, verificar estado final contra la rama origen (`git diff HEAD <source> -- <ficheros tocados>`); si algun fichero difiere, mostrar warning de promocion parcial antes de generar delta.
- No intentar resolver conflictos automaticamente.

### Criterios De Aceptacion

- Dado un conjunto de commits validos, cuando se ejecuta el cherry-pick, entonces se aplican en orden.
- Dado que un commit genera conflicto, cuando falla el comando, entonces el flujo se detiene y muestra archivos conflictivos clasificados por tipo.
- Dado que el usuario resuelve conflictos por cualquier medio externo, cuando la TUI relee el estado del repo, entonces la lista de conflictos se actualiza sola sin intervencion del usuario.
- Dado que quedan conflictos sin resolver o sin stagear, cuando el usuario intenta continuar, entonces la opcion esta deshabilitada con el detalle de lo pendiente.
- Dado que un fichero staged contiene marcadores de conflicto, cuando se valida antes de continuar, entonces se bloquea el continue y se senala el fichero.
- Dado que todo esta resuelto y staged, cuando el usuario selecciona continuar, entonces DeployDeck ejecuta `git cherry-pick --continue` de forma no interactiva.
- Dado que el usuario ejecuto `--continue` o `--abort` fuera de DeployDeck, cuando la TUI refresca, entonces detecta el estado real y se resincroniza.
- Dado que el usuario cierra la TUI con un conflicto abierto, cuando reabre DeployDeck, entonces se ofrece retomar el run en la pantalla de conflicto con su contexto.
- Dado que el usuario aborta, cuando confirma, entonces DeployDeck ejecuta `git cherry-pick --abort` y marca el run como abortado.
- Dado un abort a mitad de secuencia, cuando el usuario confirma, entonces se le ofrece limpiar la rama temporal con los picks parciales aplicados.
- Dado un cherry-pick vacio, cuando se detecta, entonces se informa que el cambio ya estaba en destino y se ofrece saltarlo con `--skip`.
- Dado que el estado final de un fichero difiere del de la rama origen, cuando terminan los picks, entonces se muestra warning de promocion parcial por fichero antes de generar el delta.
- Dado un cherry-pick fallido, entonces DeployDeck no genera delta ni valida Salesforce.

### Informacion Tecnica

Comandos base:

```bash
git cherry-pick <sha>
git status --porcelain
git diff --name-only --diff-filter=U
git cherry-pick --continue
git cherry-pick --skip
git cherry-pick --abort
git diff HEAD <source> -- <ficheros tocados>
```

Estados recomendados:

```text
CherryPickPending
CherryPickRunning
CherryPickConflict
CherryPickEmpty
CherryPickCompleted
PickVerification
CherryPickAborted
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Cherry-Pick En Progreso` y `Conflicto De Cherry-Pick`.

### Test E2E

- Harness: repo git temporal, sin org (es el ejemplo de referencia; el helper `newTempRepo` se reutiliza en toda la familia Git).
- Seed: `main` + rama `UAT` + feature con 2 commits (`a.cls`, `b.cls`).
- Asserta: la rama temporal contiene ambos cambios, su contenido == rama origen y el orden es topologico; ante conflicto el flujo se detiene con los ficheros clasificados por tipo (texto/binario/modify-delete); mientras queden paths sin mergear, sin stagear o con marcadores `<<<<<<<` en ficheros staged, la opcion de continuar queda deshabilitada con el detalle de lo pendiente; al resolver y stagear por fuera, la relectura periodica del repo actualiza la lista de conflictos sin accion en la TUI y solo entonces se habilita `git cherry-pick --continue` no interactivo; ante fallo no se genera delta ni se valida.
- Variantes: conflicto (texto, binario, modify/delete), pick vacio -> `--skip`, abort a mitad con limpieza de rama parcial, verificacion post-pick que detecta promocion parcial, reconciliacion tras `--continue`/`--abort` externo.
- En CI: si.

## HU-007 - Generar Delta Package

Prioridad: Alta  
Tipo: Producto  
Fase: Delta Salesforce

### Historia

Como desarrollador, quiero generar automaticamente un delta package para validar solo la metadata modificada.

### Objetivo

Reducir alcance de validaciones Salesforce y evitar packages manuales incompletos.

### Tareas

- Crear modulo `internal/delta`.
- Leer `sourceDirs`, `outputDir`, `ignoreFile` e `ignoreDestructiveFile` desde configuracion.
- Spike inicial: verificar si la version pineada de `sfdx-git-delta` soporta multiples `--source-dir`; si no, iterar por directorio y fusionar packages.
- Generar artefactos bajo `.deploydeck/manifest/` (ignorado por Git segun HU-001) para no ensuciar el working tree.
- Ejecutar `sf sgd source delta` comparando `origin/<target>` contra `HEAD`.
- Validar existencia de `package.xml` generado.
- Validar existencia de destructive changes si aplica.
- Guardar paths generados en `DeploymentPlan`.
- Guardar salida raw para diagnostico.

### Criterios De Aceptacion

- Dado que hay cambios Salesforce, cuando se genera delta, entonces se crea `package.xml`.
- Dado que hay metadata eliminada, cuando se genera delta, entonces se crea `destructiveChanges.xml`.
- Dado que el package queda vacio, entonces se muestra advertencia y se bloquea validacion salvo confirmacion futura.
- Dado que `sfdx-git-delta` falla, entonces se muestra stderr/stdout y no se ejecuta validacion.

### Informacion Tecnica

Comando base:

```bash
sf sgd source delta \
  --from origin/<target> \
  --to HEAD \
  --output-dir .deploydeck/manifest/delta/<ticket>-to-<target> \
  --generate-delta \
  --source-dir <source-dir>
```

Artefactos esperados:

```text
.deploydeck/manifest/delta/<ticket>-to-<target>/package/package.xml
.deploydeck/manifest/delta/<ticket>-to-<target>/destructiveChanges/destructiveChanges.xml
.deploydeck/manifest/delta/<ticket>-to-<target>/destructiveChanges/package.xml
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Resumen De Package`.

### Test E2E

- Harness: repo git temporal + `sfdx-git-delta` real, sin org.
- Seed: cambios Salesforce en `force-app` entre `origin/UAT` y `HEAD`, incluyendo metadata borrada.
- Asserta: se genera `package.xml` bajo `.deploydeck/manifest/`; con borrados aparece `destructiveChanges.xml`; los paths quedan en el plan y el raw guardado; el working tree sigue limpio (los artefactos solo se escriben bajo `.deploydeck/`, ignorado por Git).
- Variantes: package vacio (aviso y validacion bloqueada salvo confirmacion futura), fallo de sgd (muestra stderr, no valida), spike multi `--source-dir`.
- En CI: si (requiere `sfdx-git-delta` instalado en el runner).

## HU-008 - Resumir Package XML Y Destructive Changes

Prioridad: Alta  
Tipo: Producto  
Fase: Delta Salesforce

### Historia

Como tech lead, quiero ver un resumen claro del package generado para revisar alcance antes de validar.

### Objetivo

Dar visibilidad del contenido del despliegue antes de ejecutar Salesforce validate.

### Tareas

- Parsear `package.xml`.
- Contar miembros por metadata type.
- Parsear `destructiveChanges.xml` si existe.
- Detectar metadata sensible.
- Mostrar archivos fuera de `sourceDirs` configurados si existen en diff.
- Mostrar warning si hay `Profile`, `PermissionSet`, `Flow`, `CustomObject`, `CustomField`.
- Bloquear o pedir confirmacion fuerte si hay destructive changes.

### Criterios De Aceptacion

- Dado un package con varios tipos de metadata, cuando se muestra el resumen, entonces aparece el conteo por tipo.
- Dado un package vacio, cuando se muestra el resumen, entonces se advierte claramente.
- Dado que existen destructive changes, cuando se muestra el resumen, entonces aparecen separados y resaltados.
- Dado que hay metadata sensible, entonces la TUI muestra advertencia antes de continuar.

### Informacion Tecnica

Modelo sugerido:

```go
type PackageSummary struct {
    Types              []MetadataTypeSummary
    DestructiveTypes   []MetadataTypeSummary
    HasDestructive     bool
    SensitiveTypes     []string
    OutsideSourceDirs  []string
    Empty              bool
}
```

Tests recomendados:

- Package normal.
- Package vacio.
- Package con destructive changes.
- Package con metadata sensible.

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Resumen De Package`.

### Test E2E

- Harness: fixtures `package.xml` / `destructiveChanges.xml` + fixture con la lista de ficheros cambiados del delta (para el chequeo de `sourceDirs`); unit puro, sin repo ni org.
- Seed: package normal, vacio, con destructive changes, con metadata sensible y con un fichero cambiado fuera de `sourceDirs`.
- Asserta: conteo correcto por tipo en `Types`; `HasDestructive` con sus `DestructiveTypes` contados por separado y no mezclados en `Types`; `SensitiveTypes` detecta `Profile`/`PermissionSet`/`Flow`/`CustomObject`/`CustomField`; `Empty`; `OutsideSourceDirs` lista los ficheros cambiados fuera de `sourceDirs`.
- Variantes: los cuatro packages fixture mas el caso con un fichero cambiado fuera de `sourceDirs`.
- En CI: si.

## HU-009 - Consultar Cola De Despliegues

Prioridad: Media  
Tipo: Producto  
Fase: Cola De Deploys

### Historia

Como desarrollador, quiero ver si hay validaciones o deploys en curso en la sandbox para entender si mi job quedara en cola.

### Objetivo

Dar visibilidad operativa del estado de la sandbox antes y durante una validacion.

### Tareas

- Crear funcion `ListDeployQueue` en `internal/salesforce`.
- Ejecutar query Tooling API contra `DeployRequest`.
- Incluir el campo `CheckOnly` para distinguir validaciones de deploys reales.
- Manejar perfiles sin permisos de Tooling API: avisar y continuar el flujo sin cola (no bloquear).
- Parsear JSON de Salesforce CLI.
- Mostrar jobs `Pending` e `InProgress`.
- Mostrar usuario, estado, fecha, progreso y tiempo transcurrido.
- Identificar posicion aproximada del job propio si existe.

### Criterios De Aceptacion

- Dado que hay jobs en curso, cuando se consulta la cola, entonces se muestran ordenados por fecha de creacion.
- Dado que no hay jobs, cuando se consulta la cola, entonces se muestra estado vacio claro.
- Dado que el job propio esta en cola, entonces se resalta y se muestra posicion aproximada.
- Dado que falla la query, entonces se muestra error accionable sin abortar necesariamente todo el flujo.
- Dado que el perfil no tiene permisos de Tooling API, cuando falla la query por permisos, entonces se avisa y el flujo continua sin la vista de cola.

### Informacion Tecnica

Comando base:

```bash
sf data query \
  --target-org <alias> \
  --use-tooling-api \
  --json \
  --query "SELECT Id, Status, CheckOnly, CreatedDate, StartDate, CompletedDate, CreatedBy.Name, NumberComponentsTotal, NumberComponentsDeployed, NumberComponentErrors, NumberTestsTotal, NumberTestsCompleted, NumberTestErrors FROM DeployRequest WHERE Status IN ('Pending','InProgress') ORDER BY CreatedDate ASC"
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Cola De Deploys`.

### Test E2E

- Harness: `sf data query` falso (JSON `DeployRequest` enlatado) en CI; alias local para real.
- Seed: JSON con jobs `Pending`/`InProgress` de varios usuarios incluido el propio, con la identidad del usuario actual fijada por el harness (ej. `sf org display` falso o inyeccion directa) para hacer determinista la deteccion del job propio; JSON de error por permisos Tooling API.
- Asserta: se listan ordenados por `CreatedDate`; cada job muestra usuario, estado, progreso (componentes/tests) y tiempo transcurrido; el job propio se resalta con posicion; `CheckOnly` distingue validacion de deploy; sin permisos -> aviso y el flujo continua.
- Variantes: cola vacia (estado vacio claro); fallo de query generico no relacionado con permisos (error accionable, no aborta necesariamente todo el flujo); job propio ausente de la cola (lista el resto sin resaltado).
- En CI: parcial (fake en CI; real contra alias en local).

## HU-010 - Ejecutar Validacion Salesforce Async

Prioridad: Alta  
Tipo: Producto  
Fase: Validacion Salesforce

### Historia

Como desarrollador, quiero validar el package contra una sandbox en modo async para comprobar el despliegue antes del PR o deploy real.

### Objetivo

Ejecutar validaciones Salesforce reproducibles y registrar el `jobId` para seguimiento.

### Tareas

- Crear funcion `ValidateDeploy` en `internal/salesforce`.
- Construir comando con manifest, target org y test level.
- Permitir ajustar el test level por ejecucion, incluyendo `RunSpecifiedTests` con lista de clases (`--tests`); el default viene de configuracion.
- Incluir destructive changes cuando aplique.
- Ejecutar con `--async --json`.
- Parsear `jobId`.
- Guardar run local inmediatamente tras obtener job.
- Mostrar job id y siguiente paso.

### Criterios De Aceptacion

- Dado un package valido, cuando se lanza validacion, entonces se obtiene un `jobId`.
- Dado que el package tiene destructive changes, cuando se lanza validacion, entonces se incluye `--post-destructive-changes`.
- Dado que el usuario elige `RunSpecifiedTests`, cuando se lanza la validacion, entonces se incluye `--tests` con las clases indicadas.
- Dado que Salesforce CLI devuelve error, entonces se muestra mensaje y JSON raw si existe.
- Dado que se obtiene `jobId`, entonces se persiste en `.deploydeck/runs/`.

### Informacion Tecnica

Comando base:

```bash
sf project deploy validate \
  --manifest <package.xml> \
  --target-org <alias> \
  --test-level <test-level> \
  --async \
  --json
```

Con destructive changes:

```bash
sf project deploy validate \
  --manifest <package.xml> \
  --post-destructive-changes <destructiveChanges.xml> \
  --target-org <alias> \
  --test-level <test-level> \
  --async \
  --json
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Validacion En Vivo`.

### Test E2E

- Harness: `sf project deploy validate` falso devolviendo `jobId`; alias local para real.
- Seed: manifest fixture con y sin destructive changes.
- Asserta: se captura el `jobId`; con destructive incluye `--post-destructive-changes` y sin destructive no lo incluye; con `RunSpecifiedTests` incluye `--tests` con las clases indicadas; el run se persiste de inmediato en `.deploydeck/runs/`.
- Variantes: error de CLI con JSON (muestra mensaje y JSON raw); error de CLI sin JSON parseable (muestra mensaje y salida cruda sin romper el flujo).
- En CI: parcial (fake en CI; e2e real con `DEPLOYDECK_E2E_ORG`).

## HU-011 - Mostrar Progreso En Vivo De Validacion

Prioridad: Alta  
Tipo: Producto  
Fase: Validacion Salesforce

### Historia

Como desarrollador, quiero ver el progreso de una validacion para entender si esta avanzando, fallando o esperando cola.

### Objetivo

Transformar el polling manual de `deploy report` en una pantalla clara y reanudable.

### Tareas

- Crear funcion `ReportDeploy` en `internal/salesforce`.
- Implementar polling configurable.
- Parsear estado general, componentes, tests, fallos y tiempos.
- Mostrar progreso en TUI.
- Guardar cada respuesta raw relevante.
- Detener polling en estados terminales.
- Permitir refrescar manualmente.
- Permitir salir dejando job activo.

### Criterios De Aceptacion

- Dado un `jobId` valido, cuando se abre la pantalla, entonces se consulta `deploy report` periodicamente.
- Dado que el job avanza, entonces la TUI actualiza componentes y tests.
- Dado que hay errores de metadata, entonces se muestran con componente, tipo y mensaje.
- Dado que hay tests fallidos, entonces se muestran nombre de clase, metodo y mensaje.
- Dado que el usuario sale, entonces el job sigue activo y el run queda reanudable.

### Informacion Tecnica

Comando base:

```bash
sf project deploy report \
  --job-id <job-id> \
  --target-org <alias> \
  --json
```

Estados terminales esperados:

```text
Succeeded
SucceededPartial
Failed
Canceled
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Validacion En Vivo` y `Resultado De Validacion`.

### Test E2E

- Harness: `sf project deploy report` falso devolviendo una secuencia de estados (`InProgress` -> terminal); alias local para real.
- Seed: secuencia de reports con componentes/tests crecientes y un fallo terminal que incluye un error de metadata (componente, tipo, mensaje) y un test fallido (clase, metodo, mensaje).
- Asserta: el polling actualiza componentes y tests y se detiene en estado terminal; los errores de metadata se muestran con componente, tipo y mensaje; los tests fallidos con clase, metodo y mensaje; salir deja el job activo y el run reanudable; cada report raw se guarda.
- Variantes: timeout, reintento de polling, refresco manual, terminal exitoso (Succeeded/SucceededPartial).
- En CI: parcial (fake en CI; real en local).

## HU-012 - Cancelar Validacion Propia

Prioridad: Media  
Tipo: Operativa  
Fase: Cola De Deploys

### Historia

Como desarrollador, quiero cancelar mi propia validacion si detecto que el package es incorrecto o ya no se necesita.

### Objetivo

Permitir liberar la cola de la sandbox sin afectar jobs de otros usuarios.

### Tareas

- Crear funcion `CancelDeploy`.
- Habilitar cancelacion solo para job asociado al run actual.
- Pedir confirmacion antes de cancelar.
- Ejecutar comando de cancelacion.
- Actualizar estado del run.
- Mostrar resultado.

### Criterios De Aceptacion

- Dado un job propio en progreso, cuando el usuario confirma cancelar, entonces DeployDeck ejecuta cancelacion.
- Dado un job ajeno, cuando se muestra en cola, entonces no aparece accion de cancelar.
- Dado que la cancelacion falla, entonces se muestra error y el run no se marca como cancelado.

### Informacion Tecnica

Comando base:

```bash
sf project deploy cancel \
  --job-id <job-id> \
  --target-org <alias>
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Confirmacion De Cancelacion`.

### Test E2E

- Harness: `sf project deploy cancel` falso; alias local para real.
- Seed: run con `jobId` propio en progreso; cola de la sandbox con al menos un job ajeno (otro `jobId`, otro usuario).
- Asserta: solo se ofrece cancelar el job del run actual; tras confirmar se ejecuta `sf project deploy cancel` con el `jobId` propio y el run pasa a `Canceled`; un job ajeno no muestra accion; un cancel fallido muestra error y no marca el run.
- Variantes: cancelacion fallida; el usuario no confirma (no se ejecuta el cancel).
- En CI: parcial (fake en CI; real contra alias en local).

## HU-013 - Guardar Historico Local Y Reanudar Runs

Prioridad: Alta  
Tipo: Operativa  
Fase: Productizacion

### Historia

Como desarrollador, quiero retomar una validacion anterior si cierro la terminal o necesito revisar resultados despues.

### Objetivo

Persistir contexto suficiente para reanudar, auditar y diagnosticar ejecuciones.

### Tareas

- Crear modulo `internal/runs`.
- Crear directorio `.deploydeck/runs/` si no existe.
- Guardar un JSON por run.
- Guardar logs y salidas raw en subdirectorio por run.
- Implementar listado de runs.
- Implementar reanudacion por `jobId` (fase Salesforce).
- Implementar reanudacion de runs en fase Git: si el run quedo en `CherryPickConflict` o `CherryPickRunning`, detectar `CHERRY_PICK_HEAD`/`.git/sequencer` al arrancar y ofrecer volver a la pantalla de conflicto con su contexto (ticket, pick N de M).
- Actualizar estado del run durante el flujo, incluido el progreso del cherry-pick (commit actual, estado).
- Aplicar politica de retencion configurable (por defecto: ultimos 30 runs o 90 dias) con comando `deploydeck runs prune`.

### Criterios De Aceptacion

- Dado que se lanza una validacion, cuando se obtiene `jobId`, entonces se crea registro local.
- Dado que se cierra la TUI, cuando se abre historial, entonces aparece el run anterior.
- Dado un run con `jobId`, cuando se selecciona reanudar, entonces se consulta `deploy report`.
- Dado un run sin job, entonces se muestra hasta que paso llego el flujo.
- Dado un run en `CherryPickConflict` y un `CHERRY_PICK_HEAD` presente en el repo, cuando arranca DeployDeck, entonces se ofrece retomar directamente la pantalla de conflicto.
- Dado un run en fase Git cuyo estado del repo ya no coincide (el usuario resolvio o aborto por fuera), cuando se retoma, entonces se resincroniza con el estado real antes de continuar.

### Informacion Tecnica

Ruta:

```text
.deploydeck/runs/<run-id>/run.json
.deploydeck/runs/<run-id>/logs/
.deploydeck/runs/<run-id>/raw/
```

Modelo minimo:

```go
type RunRecord struct {
    ID                 string
    Ticket             string
    TargetBranch       string
    TargetOrg          string
    DeployBranch       string
    JobID              string
    Status             string
    CreatedAt          time.Time
    UpdatedAt          time.Time
    Commits            []string
    PickIndex          int
    PickTotal          int
    CurrentCommit      string
    TestLevel          string
    PackageXML         string
    DestructiveChanges string
    PRUrl              string
    SourceRunID        string
}
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Historial De Runs`.

### Test E2E

- Harness: filesystem temporal (`.deploydeck/runs/`) + repo git temporal + `sf project deploy report` falso, sin org.
- Seed: run guardado en `CherryPickConflict` con `CHERRY_PICK_HEAD` presente; otro run en `CherryPickConflict` pero con el repo ya limpio (resuelto o abortado por fuera, sin `CHERRY_PICK_HEAD`); run con `jobId`; run sin job; mas de `keepLast` runs, alguno mas viejo que `keepDays`, para ejercitar la retencion.
- Asserta: al lanzar validacion se crea el registro; el historial lista los runs; un run con `jobId` reanuda por `deploy report`; un run en conflicto ofrece volver a la pantalla de conflicto con su contexto (ticket, pick N de M); si el estado real cambio (resuelto/abortado por fuera) se resincroniza; se aplica retencion `keepLast`/`keepDays` y `runs prune`.
- Variantes: run sin job muestra hasta que paso llego el flujo.
- En CI: si (sin org).

## HU-014 - Preparar Push Y PR

Prioridad: Media  
Tipo: Producto  
Fase: Productizacion

### Historia

Como desarrollador, quiero hacer push de la rama validada y ver la informacion necesaria para abrir PR.

### Objetivo

Cerrar el flujo de preparacion sin reemplazar el proceso formal de revision.

### Tareas

- Detectar validacion exitosa.
- Mostrar comando de push.
- Ejecutar push si el usuario confirma.
- Mostrar base y compare para PR.
- Generar titulo sugerido.
- Detectar disponibilidad y autenticacion de `gh` (`gh auth status`).
- Si `gh` esta disponible: ofrecer crear el PR con `gh pr create`, mostrando el comando antes y pidiendo confirmacion; nunca crear el PR sin accion explicita del usuario.
- Si `gh` no esta disponible: mostrar la URL de compare derivada del remoto `origin` para abrir el PR en el navegador.
- Registrar en el run la URL del PR creado.

### Criterios De Aceptacion

- Dado que la validacion fue exitosa, cuando termina el flujo, entonces se ofrece push de rama.
- Dado que la validacion fallo, entonces no se ofrece push como accion principal.
- Dado que el usuario confirma push, entonces se ejecuta `git push -u origin <branch>`.
- Dado que el push termina OK, entonces se muestra base, compare y titulo sugerido de PR.
- Dado que `gh` esta instalado y autenticado, cuando el usuario confirma crear PR, entonces se ejecuta `gh pr create` y se muestra la URL resultante.
- Dado que `gh` no esta disponible o no esta autenticado, entonces se muestra la URL de compare y el flujo continua sin error.
- Dado que la creacion del PR falla, entonces se muestra el error y los datos para crearlo manualmente.

### Informacion Tecnica

Comando base:

```bash
git push -u origin <deploy-branch>

gh auth status
gh pr create --base <target-branch> --head <deploy-branch> --title "<ticket> - Promote changes to <target-branch>"
```

Datos de PR:

```text
base: <target-branch>
compare: <deploy-branch>
title: <ticket> - Promote changes to <target-branch>
url compare (fallback sin gh): https://github.com/<org>/<repo>/compare/<target>...<deploy-branch>
```

`gh` es dependencia opcional: chequeo informativo en el doctor (HU-001), nunca bloqueante.

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Push Y PR`.

### Test E2E

- Harness: repo git temporal con remoto bare local + `gh` falso, sin org real.
- Seed: rama deploy validada; push contra el remoto bare local; para derivar el compare, `origin` con URL estilo GitHub en SSH (`git@github.com:org/repo.git`) y HTTPS; `gh` en tres estados: disponible y autenticado, disponible pero sin autenticar, y ausente.
- Asserta: push a `origin` de la rama con upstream (`git push -u`); muestra base, compare y titulo (`<ticket> - Promote changes to <target>`); con `gh` autenticado y confirmacion explicita se ejecuta `gh pr create --base <target> --head <deploy>` y se registra la URL en `PRUrl` del run; sin accion explicita del usuario no se crea ningun PR; con `gh` ausente o sin autenticar se muestra la URL de compare `https://github.com/<org>/<repo>/compare/<target>...<deploy>` normalizada tanto desde origin SSH como HTTPS y el flujo continua sin error; un fallo de PR muestra los datos para hacerlo manual.
- Variantes: validacion fallida -> no ofrece push como accion principal.
- En CI: si (`gh` falso; remoto bare local).

### Idea Futura (Opcional): Titulo Y Descripcion De PR Con Modelo Local

Extension opcional de "Generar titulo sugerido": usar un modelo local pequeno
(Gemma 3 1B/4B, Qwen2.5-Coder 1.5B/3B, via Ollama u otro servidor) para redactar
el titulo (conventional-commit) y la descripcion del PR a partir del delta y los
commits del ticket. Principios (coherentes con como DeployDeck trata git/sf/sgd/gh):

- NO bundlear ni instalar el modelo desde el paquete. Es una dependencia externa
  que el dev tiene corriendo; DeployDeck solo apunta a ella.
- Config en `deploydeck.yaml`, bloque nuevo opcional:
  `ai: { endpoint: "http://localhost:11434", model: "gemma3:4b", enabled: true }`.
- Chequeo INFORMATIVO/no bloqueante en el doctor (HU-001): endpoint accesible +
  modelo disponible. Igual que los checks de `gh`/git-hooks/gpgsign.
- Degradado elegante: sin `ai` configurado o inalcanzable -> no se ofrece la
  generacion; el flujo de push/PR sigue igual (mismo patron que el degradado por
  permisos de la cola en HU-009).
- Integracion via HTTP al endpoint (puerto), no shell-out obligatorio, para
  soportar Ollama / LM Studio / llama.cpp / remoto compatible. Cuidar diffs
  grandes (truncar/resumir por el limite de contexto del modelo pequeno).
- Fuera del MVP de HU-014; se implementa solo si se prioriza.

## HU-015 - Quick Deploy Opcional

Prioridad: Baja  
Tipo: Operativa  
Fase: Futuro

### Historia

Como release manager, quiero ver un comando de quick deploy cuando una validacion fue exitosa para reutilizarla si el proceso lo permite.

### Objetivo

Soportar escenarios controlados de release sin convertir DeployDeck en herramienta de deploy productivo por defecto.

### Tareas

- Detectar validaciones exitosas elegibles: con tests requeridos ejecutados y menos de 10 dias de antiguedad (limite de Salesforce para quick deploy).
- Mostrar comando sugerido, no ejecutarlo por defecto.
- Requerir confirmacion fuerte si se habilita ejecucion futura.
- Bloquear quick deploy a produccion salvo configuracion explicita.
- Registrar accion en historial.

### Criterios De Aceptacion

- Dado que una validacion fue exitosa, cuando se consulta el resultado, entonces se puede mostrar comando de quick deploy.
- Dado que la validacion tiene mas de 10 dias o no corrio los tests requeridos, entonces no se muestra como elegible.
- Dado que el entorno es produccion, entonces quick deploy no se ejecuta sin configuracion explicita.
- Dado que el usuario no confirma, entonces no se ejecuta ningun deploy.
- Dado un entorno sin gate y no productivo, cuando la validacion termina bien, entonces el resultado ofrece `x` para abrir esta misma confirmacion (ver HU-020).

### Informacion Tecnica

Comando base:

```bash
sf project deploy quick \
  --job-id <job-id> \
  --target-org <alias>
```

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Quick Deploy Opcional`.

### Test E2E

- Harness: runs fixture (`.deploydeck/runs/`) con validaciones exitosas + `sf project deploy quick` falso; alias local para real.
- Seed: validacion exitosa elegible (< 10 dias, tests requeridos ejecutados), una no elegible por antiguedad (> 10 dias) y una no elegible por test level (exitosa pero sin ejecutar los tests requeridos).
- Asserta: la elegible muestra el comando con su `--job-id`; ninguna no elegible (por antiguedad o por test level) lo ofrece; produccion no ejecuta sin config explicita; sin confirmacion fuerte no despliega; con ejecucion habilitada y confirmacion fuerte sobre un destino permitido se ejecuta `sf project deploy quick` con el `--job-id` correcto y la accion queda registrada en el run.
- Variantes: elegibilidad por antiguedad y por test level.
- En CI: parcial (fake en CI; real via alias en local; fase Futuro).

## HU-016 - Re-Promocionar Ticket Entre Ambientes

Prioridad: Alta  
Tipo: Producto  
Fase: Productizacion

### Historia

Como desarrollador, quiero reutilizar los commits de una promocion anterior del mismo ticket para llevarlos al siguiente ambiente sin re-seleccionar a mano.

### Objetivo

Garantizar consistencia entre ambientes: el mismo ticket viaja por `INT -> UAT -> Release -> main` tres o cuatro veces, y cada re-seleccion manual es una oportunidad de olvidar un commit. El historico deja de ser un log pasivo y se convierte en la fuente de la siguiente promocion.

### Tareas

- Al iniciar una promocion, buscar runs previos del mismo ticket hacia el ambiente anterior.
- Si existe un run con validacion exitosa, ofrecer "promocionar los mismos N commits" precargando la seleccion.
- Mapear los SHAs del run previo a sus equivalentes en el nuevo origen (patch-id) cuando difieran.
- Permitir ajustar la seleccion precargada antes de continuar.
- Registrar en el nuevo run la referencia al run origen.

### Criterios De Aceptacion

- Dado un run previo exitoso del mismo ticket, cuando se inicia una promocion al siguiente ambiente, entonces se ofrece reutilizar sus commits.
- Dado que el usuario acepta, entonces la seleccion queda precargada con los commits equivalentes y editable.
- Dado que un commit del run previo no se encuentra en el nuevo origen, entonces se avisa explicitamente en lugar de omitirlo en silencio.
- Dado que se completa la promocion, entonces el run registra de que run proviene.

### Mockup TUI

Ver `docs/MOCKUPS_TUI.md`, pantalla `Historial De Runs`.

### Test E2E

- Harness: repo git temporal + runs fixture, sin org.
- Seed: run previo exitoso del ticket hacia el ambiente anterior; un run previo del mismo ticket con validacion fallida (no elegible); nuevo origen con SHAs equivalentes (distinto SHA, mismo patch-id) y un commit ausente.
- Asserta: se ofrece reutilizar los N commits precargados y editables; se mapean los SHAs por patch-id; el commit ausente se avisa explicitamente; el nuevo run registra `SourceRunID`.
- Variantes: seleccion precargada editada antes de continuar; run previo con validacion fallida no ofrece precarga; ticket sin run previo cae al flujo manual sin precarga.
- En CI: si.

## HU-017 - Limpieza De Ramas Y Runs

Prioridad: Media  
Tipo: Operativa  
Fase: Productizacion

### Historia

Como desarrollador, quiero que DeployDeck limpie las ramas temporales y los runs antiguos para que el repo no acumule ramas muertas.

### Objetivo

Evitar la acumulacion de ramas `deploy/*` obsoletas y devolver siempre al usuario a un estado conocido del repo.

### Tareas

- Al finalizar o abandonar un flujo, restaurar la rama en la que estaba el usuario al empezar.
- Ofrecer borrar la rama temporal local (y remota si se hizo push) tras merge del PR o abandono.
- Detectar ramas `deploy/*` huerfanas de runs anteriores y ofrecer limpiarlas en lote.
- Aplicar la politica de retencion de runs (`runs.keepLast` / `runs.keepDays`).
- Nunca borrar ramas con trabajo sin push sin confirmacion explicita.

### Criterios De Aceptacion

- Dado que el flujo termina o se aborta, entonces el usuario vuelve a su rama original.
- Dado un PR mergeado o un flujo abandonado, cuando el usuario confirma, entonces se borra la rama temporal.
- Dado que existen ramas `deploy/*` huerfanas, cuando se abre la limpieza, entonces se listan con su antiguedad y estado de push.
- Dado que una rama tiene commits sin push, entonces no se borra sin confirmacion fuerte.

### Test E2E

- Harness: repo git temporal con remoto bare local + `.deploydeck/runs/`, sin org.
- Seed: rama original del usuario; ramas `deploy/*` huerfanas con y sin push; runs antiguos fuera de retencion.
- Asserta: al terminar/abortar se restaura la rama original; un PR mergeado o abandono borra la rama temporal tras confirmar, y si la rama se habia pusheado tambien se elimina su ref remota en el bare local; las huerfanas se listan con antiguedad y estado de push; una rama con commits sin push no se borra sin confirmacion fuerte; los runs fuera de `keepLast`/`keepDays` se eliminan y los recientes se conservan.
- Variantes: abort a mitad de secuencia.
- En CI: si.

## HU-018 - Modos Standalone: Delta Y Validacion Sueltas

Prioridad: Media  
Tipo: Producto  
Fase: Futuro

### Historia

Como desarrollador, quiero generar un delta o validar un package existente sin pasar por el flujo completo de promocion, para usar DeployDeck con ramas preparadas a mano.

### Objetivo

Dar soporte real a las entradas "Generar delta package" y "Validar package contra sandbox" del menu principal, que hoy no tienen flujo definido.

### Tareas

- Modo delta standalone: elegir rama base y ref actual, generar delta y mostrar resumen (reutiliza HU-007/HU-008).
- Modo validacion standalone: elegir un `package.xml` existente y sandbox, lanzar validacion (reutiliza HU-010/HU-011).
- Crear run local tambien en estos modos.
- Hasta que se implementen, ocultar ambas entradas del menu principal.

### Criterios De Aceptacion

- Dado un repo con una rama preparada a mano, cuando se usa el modo delta, entonces se genera y resume el package sin cherry-picks.
- Dado un `package.xml` existente, cuando se usa el modo validacion, entonces se lanza y monitoriza igual que en el flujo completo.
- Dado que los modos no estan implementados, entonces no aparecen en el menu.

### Test E2E

- Harness: repo git temporal (+ `sfdx-git-delta`) para el modo delta; `sf` falso / alias local para el modo validacion.
- Seed: rama preparada a mano; `package.xml` existente.
- Asserta: el modo delta genera `package.xml` bajo `.deploydeck/manifest/` y su resumen por tipo sin cherry-picks; el modo validacion captura el `jobId` y hace polling hasta estado terminal igual que el flujo completo; ambos crean run local en `.deploydeck/runs/`; las entradas del menu aparecen y quedan operativas al estar los modos implementados (ocultas mientras no lo esten).
- Variantes: modo validacion con `package.xml` inexistente o invalido (error accionable, no lanza validacion); modo delta con delta vacio (reutiliza el aviso de HU-007/HU-008).
- En CI: parcial (delta en CI; validacion con fake/alias).

## HU-019 - Pipeline De Release De DeployDeck

Prioridad: Media  
Tipo: Tecnica  
Fase: Productizacion

### Historia

Como equipo, queremos un pipeline de CI/release para DeployDeck que compile, teste y publique binarios versionados, para distribuir la herramienta sin builds manuales.

### Objetivo

Cumplir "binarios distribuibles" de la Fase 5 con un proceso repetible: cada release etiquetada produce binarios para macOS (y preparados para Linux/Windows).

### Tareas

- CI en cada PR: build, `go vet`, tests.
- Release con `goreleaser` al etiquetar version semver: compilar binarios para macOS (amd64 + arm64), Linux y Windows.
- Publicar binarios y checksums en GitHub Releases.
- Distribucion via package manager (decision tomada): Homebrew tap propio para macOS/Linux (`brew install <org>/tap/deploydeck`) y Scoop bucket para Windows (`scoop install deploydeck`), ambos actualizados automaticamente por goreleaser en cada release.
- Fallback universal para devs con Go: `go install <module>/cmd/deploydeck@latest`.
- Descartados en el MVP: winget y chocolatey (mas friccion; reevaluar solo si el proyecto se hace publico).
- Incluir version embebida en el binario (`deploydeck --version`).
- Aviso de nueva version disponible al arrancar (chequeo no bloqueante).
- Documentar instalacion y actualizacion en el README.

### Criterios De Aceptacion

- Dado un PR, cuando se abre, entonces CI ejecuta build, `go vet` y tests.
- Dado un tag semver, cuando se publica, entonces se generan binarios adjuntos a la release y se actualizan la formula Homebrew y el manifiesto Scoop.
- Dado un usuario macOS/Linux, cuando ejecuta `brew install`, entonces obtiene el binario; dado un usuario Windows, cuando ejecuta `scoop install`, entonces obtiene el binario.
- Dado un binario instalado, cuando se ejecuta `--version`, entonces muestra la version de la release.
- Dado que existe una version mas nueva, cuando arranca la TUI, entonces se avisa sin bloquear.

Nota (decision pendiente): si el repo de DeployDeck es privado, las releases tambien lo son y `brew`/`scoop` requieren un token de GitHub por usuario; si es publico, la instalacion es sin friccion. La eleccion publico/privado condiciona la UX de instalacion.

Infraestructura necesaria (una vez): dos repos auxiliares, `homebrew-tap` y `scoop-bucket`, mas un token con permiso de escritura sobre ellos expuesto al workflow de release.

### Test E2E

- Harness: el propio CI (GitHub Actions) + `goreleaser --snapshot` en dry-run + endpoint de GitHub Releases falso (JSON enlatado) para el chequeo de nueva version.
- Seed: tag semver de prueba.
- Asserta: en cada PR corre build + `go vet` + tests; `goreleaser check` valida la config y `goreleaser --snapshot` produce binarios para macOS/Linux/Windows y genera la formula Homebrew y el manifiesto Scoop en `dist/` (en snapshot no publica al tap/bucket); `deploydeck --version` coincide con la version inyectada por ldflags; con una version enlatada mas nueva, al arrancar la TUI se muestra el aviso.
- Variantes: endpoint de releases caido o lento -> el arranque no se bloquea (chequeo con timeout y error ignorado).
- En CI: si (es CI en si mismo; la release real solo se dispara al taggear).

## HU-020 - Deploy A Entorno Sin Gate Desde El Resultado

Prioridad: Media  
Tipo: Operativa  
Fase: Productizacion

### Historia

Como desarrollador, quiero desplegar a un entorno de test (p. ej. DEV) justo despues de una validacion exitosa, sin pasar por el gate de PR ni buscar el run en el historial.

### Tareas

- Un entorno sin `gates` (o con `enabled: false`) se despliega sin PR, aprobaciones ni firma; la gobernanza es opt-in por entorno.
- En la pantalla de resultado, ofrecer `x desplegar` solo si el target no tiene gate, no es produccion y el run es elegible (HU-015). Una rama fuera de `branches` se trata como produccion y no recibe la oferta.
- Reutilizar la confirmacion `DESPLEGAR` y el mismo despacho de HU-015; Esc/q vuelven al resultado.
- Con `quickDeploy.allowExecution: false` o un run no elegible, mostrar la oferta como no disponible con su razon; `x` no hace nada.
- Documentar en el README el default sin gate y el riesgo del mapeo `branches`.

### Criterios De Aceptacion

- Dado un target sin gate y un run elegible, cuando la validacion termina bien, entonces el resultado muestra `x desplegar`; `x` abre `DESPLEGAR`, y tras confirmarlo se ejecuta `sf project deploy quick`.
- Dado un target con gate habilitado o de produccion, entonces no hay oferta ni tecla `x` en el resultado.
- Dado `allowExecution: false` o un run no elegible, entonces se muestra la razon y nunca se ejecuta.

### Test E2E

- Harness: `runs.Writer` temporal + `sf` falso.
- Seed: run `Queued` en un target sin gate.
- Asserta: validacion exitosa -> `x` -> `DESPLEGAR` -> `QuickDeploy` con el JobID/alias del run y `QuickDeployedAt` registrado; Esc vuelve al resultado.
- Variantes: gate habilitado, produccion, rama no mapeada, run inelegible, `allowExecution: false`.
- En CI: si.

## HU-021 - Tablero de release (solo lectura)

Prioridad: Media  
Tipo: Operativa  
Fase: Productizacion

### Historia

Como responsable de la release, quiero ver un resumen de las ultimas semanas con el estado de cada historia (en que ramas de entorno esta mergeada y si es candidata a release), sin reconstruirlo a mano PR por PR.

### Tareas

- Comando `deploydeck release status [TICKET] [--since <ventana>] [--release <rama>] [--all]`, de solo lectura: no hace fetch, no escribe en el repositorio y no crea ficheros. Solo git (`origin/<rama>`); sin `gh`, sin Jira y sin pantalla TUI.
- Leer los hechos de los asuntos de los merge commits (`Merge pull request #N from …`, `Merge branch '…'`, `Merge remote-tracking branch 'origin/…'`) de cada rama de entorno dentro de la ventana, y de todo el historial alcanzable desde produccion.
- Agrupar por ticket (`ticketPatterns`, sin distinguir mayusculas, normalizado: `otacupyr2371` -> `OTACUPYR-2371`) y asignar un unico estado: `SIN TICKET`, `EN MAIN`, `EN RELEASE`, `CANDIDATA` o `EN CURSO`.
- Seccion opcional `release:` en `deploydeck.yaml` (`environments`, `branchPattern`, `candidateRequires`, `window`) con defaults derivados de `branches`.
- Ventana: `--since`, si no `release.window`, si no desde que la release anterior llego a produccion (60 dias si no hay release anterior). La cabecera dice de donde sale la ventana y la hora del ultimo fetch.
- Para cada candidata, comparar la rama base (la que no lleva sufijo de entorno) con lo mergeado en el entorno requerido usando `git cherry`, y avisar (`base ≠ UAT`, `sin rama base`, `base no comparable`) sin bloquear ni cambiar el estado.
- Mostrar aparte, por nombre de rama, las ramas mergeadas sin ticket.
- Con `TICKET`, imprimir el bloque de detalle de esa historia: una linea por entorno con PR, fecha y rama, y la linea de estado.
- Documentar el comando en el README.

### Criterios De Aceptacion

- Dado un ticket mergeado dentro de la ventana en una rama de `candidateRequires` y ausente de produccion, cuando se ejecuta `deploydeck release status`, entonces aparece en `CANDIDATAS` con `✔` en sus entornos y su rama base en `RAMA`.
- Dado un ticket mergeado solo en entornos no requeridos, cuando se ejecuta el comando, entonces aparece en `EN CURSO` con `falta <A>` o `falta <A> o <B>`.
- Dado un ticket cuyo merge es alcanzable desde produccion, cuando se ejecuta el comando, entonces cuenta en `EN MAIN`, que se muestra plegada salvo con `--all`.
- Dado `--release <rama>`, cuando el ticket esta mergeado en `origin/<produccion>..origin/<rama>`, entonces aparece en `EN RELEASE` y el tablero incorpora la columna `RELEASE`.
- Dada una candidata cuya rama base no tiene algun commit de lo mergeado en el entorno requerido, cuando se ejecuta el comando, entonces la fila lleva `⚠ base ≠ UAT (N de M commits sin equivalente)` y sigue siendo candidata.
- Dado un `TICKET` con datos en la ventana, cuando se ejecuta `deploydeck release status TICKET`, entonces se imprime su bloque de detalle; dado un `TICKET` sin datos, entonces el comando falla con `release status: no data for <TICKET> in the window`.
- Dado un `--since` invalido, una configuracion sin `branches.production` o una rama de entorno que no existe en `origin`, cuando se ejecuta el comando, entonces falla con salida distinta de cero, un error con prefijo `release status: ` y sin tablero en stdout.
- Dado cualquier resultado, cuando el comando termina, entonces las refs y el arbol de trabajo quedan intactos y no se ha hecho fetch.

### Test E2E

- Harness: repo git temporal con refs `origin/*` publicadas con `git update-ref` (sin remoto) y un `deploydeck.yaml` minimo.
- Seed: una historia cherry-pickeada a `-INT` y `-UAT` y mergeada por PR en ambos entornos, otra mergeada solo en INT, y una tercera mergeada solo en una rama de release.
- Asserta: fila candidata, fila en curso y linea de resumen del tablero; bloque de detalle de un ticket; refs y ficheros identicos antes y despues.
- Variantes: `--since` valido e invalido, `release.window`, `--release`, `--all`, sin `branches.production`, rama de entorno inexistente en `origin`, ticket desconocido.
- En CI: si.

## HU-022 - Autenticacion con Jira

Prioridad: Media  
Tipo: Operativa  
Fase: Productizacion

### Historia

Como persona que empieza de cero con DeployDeck, quiero ejecutar un comando, pegar mi token de Jira y que quede guardado de forma segura en mi equipo (macOS, Windows o Linux), para que DeployDeck pueda hablar con Jira sin que el token acabe en un fichero, un log o el historial de la shell.

### Tareas

- Seccion opcional `jira` en `deploydeck.yaml` con `server` (URL `https` sin path, query ni credenciales) y `project` (clave de proyecto, opcional). El email y el token nunca van en ese fichero.
- Guardar el token en el almacen de credenciales del sistema operativo (Keychain en macOS, Credential Manager en Windows, Secret Service en Linux): una entrada por servidor, servicio `deploydeck-jira`, cuenta = host del servidor.
- Resolver credenciales en orden: `DEPLOYDECK_JIRA_HOST` + `DEPLOYDECK_JIRA_EMAIL` + `DEPLOYDECK_JIRA_TOKEN` (las tres o ninguna; solo se usan si `DEPLOYDECK_JIRA_HOST` coincide con el host de `jira.server`, sin distinguir mayusculas), despues el almacen del sistema. `JIRA_API_TOKEN` no se lee.
- Cliente Jira Cloud REST v3 solo `https`, con Basic auth, timeout de 15 s, sin seguir redirecciones; la identidad se comprueba siempre con `GET /rest/api/3/myself` y el proyecto con `GET /rest/api/3/project/<clave>`.
- `deploydeck jira login [--email <e>] [--token-stdin]`: pide email y token (token sin eco), verifica identidad y proyecto ANTES de guardar. No existe flag ni argumento que reciba el token.
- `deploydeck jira logout`: borra la entrada del servidor configurado.
- `deploydeck jira status`: solo lectura; muestra servidor, origen de las credenciales y el resultado de las dos comprobaciones.
- Chequeo `Jira` en `deploydeck doctor`, informativo y nunca bloqueante.
- Documentar en el README la seccion `jira`, los comandos, donde se guarda el token, las variables de entorno y `--token-stdin`.

### Criterios De Aceptacion

- Dado `jira.server` configurado y un token valido, cuando se ejecuta `deploydeck jira login` y se pegan email y token, entonces Jira los verifica, el token queda en el almacen de credenciales del sistema y se muestra servidor, usuario, `✔ Autenticado` y, si hay `jira.project`, `✔ Proyecto <CLAVE> visible`.
- Dado un token que Jira rechaza o un proyecto que la cuenta no ve, cuando se ejecuta `jira login`, entonces falla con el motivo y no se guarda nada.
- Dado `--token-stdin` sin `--email`, o una entrada estandar que no es un terminal sin `--token-stdin`, cuando se ejecuta `jira login`, entonces falla con un error que indica como corregirlo.
- Dado que no hay almacen de credenciales disponible, cuando `jira login` intenta guardar, entonces falla, sugiere `DEPLOYDECK_JIRA_HOST`, `DEPLOYDECK_JIRA_EMAIL` y `DEPLOYDECK_JIRA_TOKEN` y nunca escribe el token en un fichero.
- Dado un token guardado, cuando se ejecuta `deploydeck jira logout`, entonces se elimina la entrada; dado que no habia ninguno, entonces lo indica y termina con exit 0.
- Dado credenciales en el almacen o en variables de entorno, cuando se ejecuta `deploydeck jira status`, entonces muestra de donde vienen y el resultado de identidad y proyecto; sin credenciales, con credenciales rechazadas o con el proyecto no visible termina con exit 1.
- Dado solo una o dos de las tres variables de entorno definidas, cuando se resuelven las credenciales, entonces es un error y no se usa ninguna.
- Dado las tres variables de entorno definidas y `DEPLOYDECK_JIRA_HOST` distinto del host de `jira.server`, cuando se resuelven las credenciales, entonces es un error que nombra los dos hosts, no se envia ninguna peticion y no se usa el almacen como alternativa.
- Dado una seccion `jira` invalida en `deploydeck.yaml`, cuando se ejecuta `jira login`, `jira logout` o `jira status`, entonces falla con el error de configuracion antes de pedir nada, enviar peticiones o tocar el almacen.
- Dado cualquier resultado del chequeo de Jira, cuando se ejecuta `deploydeck doctor`, entonces el chequeo `Jira` es OK o warning, nunca bloqueante, y se omite si `jira` no esta configurado.
- Dado cualquier camino de estos comandos (exito, rechazo, fallo de red, fallo del almacen), entonces el token no aparece en stdout, stderr, mensajes de error, ficheros ni argumentos de proceso.

### Test E2E

- Harness: `deploydeck.yaml` temporal + almacen de credenciales en memoria + servidor Jira falso (`httptest` TLS) + entrada estandar y terminal falsos.
- Seed: `jira.server` apuntando al servidor falso, con y sin `jira.project`; almacen vacio o con una entrada previa.
- Asserta: `jira login` verifica identidad y despues proyecto, guarda la entrada `{"email","token"}` y su stdout coincide con el esperado; `jira status` informa el origen (almacen o entorno); `jira logout` borra la entrada; `doctor` incluye el chequeo `Jira` sin bloquear.
- Variantes: 401/403 de Jira, proyecto 404, servidor caido o status inesperado, `--token-stdin` sin `--email`, stdin no terminal, email o token vacios, `jira.server` ausente, almacen que falla, solo una o dos de las tres variables de entorno, `DEPLOYDECK_JIRA_HOST` distinto del host configurado, seccion `jira` invalida, servidor que devuelve la cabecera `Authorization` en el cuerpo (el token no se filtra).
- En CI: si (nunca toca el almacen real ni un Jira real).

## HU-023 - Estado de Jira en el tablero de release

Prioridad: Media  
Tipo: Operativa  
Fase: Productizacion

### Historia

Como persona que prepara una release, quiero ver en el tablero de release el estado que Jira da a cada historia junto a lo que dice git, con un aviso donde no coinciden y la fecha de la proxima release, para detectar a tiempo las historias mergeadas que Jira no da por listas y las que Jira da por cerradas sin estar en produccion.

### Tareas

- Tres claves opcionales en la seccion `jira` de `deploydeck.yaml`: `readyStatuses` (estados de Jira que significan "lista para liberar"), `doneStatuses` (estados que significan "liberada") y `releaseVersionPattern` (glob sobre los nombres de version; por defecto `Release *`). Los estados se comparan sin distinguir mayusculas y sin espacios alrededor.
- Cliente Jira de solo lectura: busqueda de issues con `GET /rest/api/3/search/jql` (`jql=key in (…)`, campos `summary,status,fixVersions`, lotes de 100 claves, paginacion con `nextPageToken`) y versiones del proyecto con `GET /rest/api/3/project/<clave>/versions`.
- Elegir la proxima release: entre las versiones no liberadas, no archivadas y cuyo nombre cumple `releaseVersionPattern`, la de fecha mas temprana que sea hoy o posterior; la fecha es `releaseDate` o, si falta, la primera `YYYY-MM-DD` del nombre.
- `deploydeck release status` consulta Jira solo si `jira.server` y `jira.project` estan configurados, no se paso `--no-jira` y hay credenciales (HU-022). Primero comprueba la identidad con `GET /rest/api/3/myself`; solo si responde bien pide las issues y las versiones.
- Enviar solo las claves que cumplen exactamente `^<jira.project>-[0-9]+$`, reconstruidas a partir de la clave de proyecto validada y del numero; nada de un nombre de rama se concatena en el JQL.
- Linea de cabecera `Jira: <host> · próxima release: <nombre> (<fecha>, faltan N días)` despues de `Último fetch:` (y de `Rama de release:`), con sus variantes `es hoy`, `faltan 1 día`, sin fecha y sin proxima release.
- Columna `JIRA` entre `MAIN` y `RAMA` con el estado de la historia, o `—` si no hay dato.
- Avisos de desacuerdo al final de la fila: `⚠ Jira no la da por lista`, `⚠ Jira la da por cerrada`, `⚠ Jira la da por lista`, `⚠ Jira sin cerrar`.
- Detalle por ticket: resumen en la primera linea, linea `JIRA` con el estado y las versiones de correccion, y el aviso como ultima linea.
- Flag `--no-jira` para imprimir el tablero solo con git.
- Quitar los caracteres de control de todo texto que viene de Jira antes de imprimirlo.
- Documentar en el README la columna, los avisos, la linea de proxima release, `--no-jira` y las tres claves nuevas.

### Criterios De Aceptacion

- Dado `jira.server` y `jira.project` configurados y credenciales validas, cuando se ejecuta `deploydeck release status`, entonces el tablero muestra la linea `Jira: <host>` con la proxima release, la columna `JIRA` con el estado de cada historia y los avisos de desacuerdo.
- Dado que `jira` no esta configurado, que falta `jira.project` o que se pasa `--no-jira`, cuando se ejecuta `release status`, entonces la salida es identica byte a byte a la del tablero sin Jira, no se lee el almacen de credenciales y no se envia ninguna peticion.
- Dado Jira configurado pero sin credenciales, con credenciales rechazadas, con un error al resolver las credenciales o con cualquier fallo de una peticion, cuando se ejecuta `release status`, entonces el tablero se imprime igual que sin Jira mas una linea `Jira: no disponible (<motivo>)` y el comando termina con exit 0.
- Dado credenciales que Jira rechaza en `/rest/api/3/myself`, cuando se ejecuta `release status`, entonces no se envia ninguna busqueda.
- Dado una seccion `jira` invalida, cuando se ejecuta `release status`, entonces falla con `release status: config: jira.…` antes de cualquier trabajo de git o de red y no imprime ningun tablero.
- Dado una fila cuyo ticket es de otro proyecto, una fila sin ticket o una clave que Jira no devuelve, cuando se pinta el tablero, entonces su columna `JIRA` es `—`, no tiene aviso de Jira y su clave no se envia a Jira.
- Dado una rama cuyo nombre contiene texto como `PROJ-1) OR project = SECRET (`, cuando se consulta Jira, entonces el JQL enviado es exactamente `key in (PROJ-1)`.
- Dado `readyStatuses` (R) y `doneStatuses` (D), cuando una `CANDIDATA` o `EN RELEASE` tiene un estado que no esta en R ni en D, entonces la fila termina con `⚠ Jira no la da por lista`; cuando una `CANDIDATA`, `EN RELEASE` o `EN CURSO` tiene un estado de D, con `⚠ Jira la da por cerrada`; cuando una `EN CURSO` tiene un estado de R, con `⚠ Jira la da por lista`; cuando una `EN MAIN` tiene un estado que no esta en D, con `⚠ Jira sin cerrar`. Cada regla necesita configuradas las listas que menciona y hay como mucho un aviso de Jira por fila.
- Dado una fila con aviso de base y aviso de Jira, cuando se pinta, entonces el de Jira va despues, separado por dos espacios; una fila `EN CURSO` mantiene primero su `falta …`.
- Dado un ticket con datos en Jira, cuando se ejecuta `release status <TICKET>`, entonces la primera linea anade ` — <resumen>`, hay una linea `JIRA` despues de `MAIN` con el estado y las versiones de correccion, solo se pide esa clave y no se piden las versiones; sin datos o con Jira no disponible el bloque es el de siempre.
- Dado un resumen, un estado o un nombre de version con saltos de linea o secuencias de escape, cuando se imprime, entonces esos caracteres de control se eliminan y no aparece ninguna linea ni secuencia de terminal falsa.
- Dado cualquier camino del comando (exito, sin credenciales, rechazo, fallo de red, servidor que devuelve la cabecera `Authorization`), entonces el token no aparece en stdout, stderr ni en el error.

### Test E2E

- Harness: repositorio git temporal + `deploydeck.yaml` con seccion `jira` + almacen de credenciales en memoria + servidor Jira falso (`httptest` TLS) que registra rutas y JQL + reloj fijo.
- Seed: historias en INT y UAT (candidata y en curso), credenciales en el almacen en memoria, issues y versiones en el servidor falso.
- Asserta: salida completa del tablero y del detalle con Jira; orden de las peticiones (`/myself`, busqueda, versiones); JQL decodificado; sin Jira o con `--no-jira` la salida es la del tablero de HU-021 y no hay peticiones ni lecturas del almacen.
- Variantes: sin credenciales, 401/403 en la identidad, 500 en la busqueda, fallo en las versiones, servidor caido, variables de entorno incompletas o de otro host, `jira.project` ausente, seccion `jira` invalida, ticket de otro proyecto, nombre de rama hostil, `--all` con `EN MAIN`, detalle de un ticket que Jira no devuelve, texto remoto con caracteres de control, servidor que devuelve las credenciales en cada campo (el token no se filtra).
- En CI: si (nunca toca el almacen real ni un Jira real).

## HU-024 - Promocion Automatica Hasta La PR

Prioridad: Alta  
Tipo: Producto  
Fase: Productizacion

### Historia

Como desarrollador, quiero que, despues de elegir ticket, commits y destino y confirmar el plan, DeployDeck ejecute solo todos los pasos siguientes, me vaya mostrando el estado, se detenga unicamente ante un bloqueo real (por ejemplo un conflicto) y me entregue el resultado final (la PR), sin tener que pulsar ocho confirmaciones que no deciden nada.

### Tareas

- Seccion opcional `automation` en `deploydeck.yaml`:

```yaml
automation:
  mode: auto            # auto | manual
  prTitle: formula      # formula | ai
  stops: [queue]        # paradas fijas: verification, package, queue, push, pr
  environments:         # por rama destino o glob, como sandboxes y gates
    "Release/*":
      mode: manual
```

- Defaults al cargar el fichero: `mode: auto` y `prTitle: formula`; sin `stops` ni `environments`. El modo de un destino se resuelve por clave exacta de `environments`, despues por glob y despues por el `mode` general; una entrada de `environments` solo cambia `mode`.
- Errores de validacion: `config: automation.mode "<v>" must be auto or manual`, `config: automation.prTitle "<v>" must be formula or ai`, `config: automation.stops entry "<v>" is not a checkpoint (allowed: verification, package, queue, push, pr)`, `config: automation.environments "<k>" has mode "<v>", must be auto or manual` y `config: automation.prTitle is ai but ai is not enabled`.
- El preview del plan sigue siendo una parada. En modo automatico muestra `Al confirmar, DeployDeck continúa solo: hace push de la rama y crea el PR.`: esa confirmacion es el consentimiento para el push y para la PR.
- Un piloto confirma por el usuario las pantallas de confirmacion pura (verificacion post-pick, resumen de package, cola de deploys, resultado de validacion, confirmacion de push y creacion de la PR) ejecutando la misma accion que su tecla. No reintenta ningun paso fallido.
- El piloto se detiene en la pantalla existente con la linea `automático en pausa: <motivo>`. Motivos:
  - `el cherry-pick no terminó limpiamente`
  - `la promoción es parcial: revisa los ficheros marcados`
  - `el package está vacío`
  - `el package incluye tipos sensibles`
  - `el package incluye cambios destructivos`
  - `no se pudo consultar la cola de deploys`
  - `la validación no terminó en Succeeded`
  - `esta corrida no tiene una validación exitosa`
  - `el push falló`
  - `la creación del PR falló`
  - `parada configurada en automation.stops`
- Significado de cada entrada de `stops`: `verification` espera en la verificacion post-pick, `package` en el resumen de package y `queue` en la cola de deploys (las tres hasta `enter`); `push` espera en el resultado de la validacion hasta `p` (la pantalla de push ya no vuelve a preguntar); `pr` espera en los datos de la PR, tras el push, hasta `g` y su confirmacion.
- El push automatico solo ocurre si la validacion de esta misma corrida termino en `Succeeded`. Un `SucceededPartial` o una rama reutilizada sin commits nuevos esperan al usuario.
- Una tecla de volver o de editar pausa el piloto; la tecla de avance de la pantalla lo reanuda. Si el usuario elimina el bloqueo en la misma pantalla (`r` en la cola, `o` en un package vacio), el piloto continua solo. Tras resolver un conflicto continua hasta la PR.
- Titulo de la PR: `formula` usa el titulo de formula y no pide sugerencia a la IA; `ai` espera la sugerencia y la usa, y si falla usa el titulo de formula.
- Sin `gh` autenticado no se crea la PR: la corrida termina con la rama pusheada y la URL de comparacion, y la pantalla muestra `Entregado sin PR: gh no está autenticado; abre el PR desde la URL de comparación.`
- El run guarda si se lanzo en automatico (campo opcional `auto` de `run.json`); al reanudarlo se respeta, salvo que la configuracion actual resuelva su destino a manual.
- Vista de progreso: mientras dura una corrida automatica, desde la creacion de la rama hasta la PR, una linea de tiempo sobre la pantalla muestra los pasos `rama de promoción`, `cherry-picks`, `verificación`, `delta`, `package`, `cola de deploys`, `validación`, `push` y `PR` con su estado: `[OK]` hecho, `[..]` en curso, `[--]` pendiente, `[!!]` esperando al usuario, `[XX]` fallido.
- Fuera de alcance: el quick deploy sigue siendo manual (gate y `DESPLEGAR` tecleado, HU-015 y HU-020); la re-promocion (HU-016) y los modos standalone (HU-018) mantienen su flujo paso a paso.
- Documentar la seccion `automation` en el README.

### Criterios De Aceptacion

- Dado un `deploydeck.yaml` sin seccion `automation`, cuando se confirma el plan de una promocion limpia con `gh` autenticado, entonces DeployDeck crea la rama, aplica los picks, genera el delta, consulta la cola, valida, hace un unico push y crea una unica PR sin mas teclas, y la pantalla termina mostrando la URL de la PR.
- Dado un destino que resuelve a automatico, cuando se muestra el preview del plan, entonces aparece la linea de consentimiento; dado un destino manual, entonces no aparece y cada pantalla espera su tecla como hasta ahora.
- Dado `mode: manual` (general o por `environments`), cuando se recorre el flujo, entonces todas las vistas son identicas byte a byte a las anteriores a esta historia.
- Dado cualquiera de los motivos de parada, cuando el flujo llega a esa pantalla, entonces no se ejecuta ningun comando y la vista muestra `automático en pausa: <motivo>`.
- Dada una entrada en `stops`, cuando el flujo llega a ese punto, entonces espera con `parada configurada en automation.stops` y continua solo despues de la tecla de avance.
- Dado un push o una creacion de PR fallidos, entonces se ejecuto exactamente un intento y el piloto espera al usuario.
- Dada una validacion `SucceededPartial`, o una rama reutilizada sin commits nuevos, entonces no hay push hasta que el usuario pulsa `p`.
- Dado un bloqueo de cola fallida, cuando el usuario pulsa `r` y la consulta responde bien, entonces la validacion arranca sin mas teclas.
- Dado `prTitle: formula`, entonces no se pide ninguna sugerencia a la IA y la PR lleva el titulo de formula; dado `prTitle: ai`, entonces la PR no se crea mientras la sugerencia esta pendiente y lleva el titulo sugerido, o el de formula si la peticion falla.
- Dado `gh` sin autenticar, entonces no se crea ninguna PR, se muestra la URL de comparacion y la linea `Entregado sin PR: …`, y el paso `PR` de la linea de tiempo queda pendiente, no fallido.
- Dado un run guardado como automatico, cuando se reanuda, entonces sigue en automatico; si su destino ahora es manual, o el `run.json` no tiene el campo `auto`, se reanuda en manual.
- Dada una re-promocion, un modo standalone o un quick deploy, entonces nada se confirma por el usuario aunque `mode` sea `auto`.
- Dada una corrida automatica, cuando la validacion esta en curso, entonces la linea de tiempo muestra los seis primeros pasos con `[OK]`, `[..] validación` y los dos ultimos con `[--]`; en una corrida manual no hay linea de tiempo.

### Test E2E

- Harness: modelo de la TUI conducido por `Model.Update` con `git` y `gh` falsos (`exec.FakeRunner`) y generador de IA falso.
- Seed: plan confirmado para `PROJ-1` hacia `UAT` con `automation.mode: auto`.
- Asserta: cada punto de control avanza solo en automatico y espera en manual; numero exacto de llamadas a `git push` y `gh pr create`; titulo enviado a `gh pr create`; linea de pausa por motivo; campo `auto` del run; pasos y linea de tiempo por fase.
- Variantes: cada motivo de parada, `stops` con `queue` y con `push`, tecla de volver, tecla de editar, bloqueo eliminado en la misma pantalla, `prTitle: ai` con exito y con fallo, `gh` sin autenticar, reanudacion con destino ahora manual, re-promocion y modos standalone, validacion de una corrida anterior en la misma sesion.
- En CI: si.

## HU-025 - CLI Para Agentes De IA

Prioridad: Alta  
Tipo: Producto  
Fase: Productizacion

### Historia

Como persona que delega promociones en un agente de IA, quiero comandos que ejecuten el mismo flujo que la TUI sin terminal, que nunca pregunten, que se detengan donde la TUI esperaria a una persona y que devuelvan un resultado estructurado con un codigo de salida, para que el agente pueda llevar un ticket hasta la PR, resolver un conflicto en el repositorio y retomar el run, sin poder desplegar ni saltarse una confirmacion.

### Tareas

- Comandos, todos con `--json`:

| Comando | Hace | Efectos |
| --- | --- | --- |
| `deploydeck plan --ticket T --target B [--source S] [--commits a,b]` | arma el plan: commits, rama, org, avisos | ninguno |
| `deploydeck promote --ticket T --target B [--source S] [--commits a,b] --yes` | ejecuta la promocion hasta la PR | rama, validacion CheckOnly, push, PR |
| `deploydeck resume --run ID [--action continue\|abort\|reuse\|recreate\|override] [--confirm-recreate] [--allow-unvalidated]` | retoma un run detenido | segun la accion |
| `deploydeck delta --base B` | genera el delta package | ficheros locales |
| `deploydeck validate --manifest P --target B` | valida un package suelto | validacion CheckOnly |
| `deploydeck runs list` / `deploydeck runs show ID` | runs y su detalle | ninguno |

- `--json` en `deploydeck doctor` y en `deploydeck release status`, sin cambiar su salida de texto ni su codigo de salida.
- Paquete `internal/headless`: ejecuta el `Model` de `internal/app` sin terminal. Ejecuta los comandos que el modelo devuelve, le entrega sus mensajes y se detiene cuando el modelo espera una tecla. No lee la entrada estandar, no pinta y nunca termina el proceso por un comando de salida. Ninguna logica de promocion se duplica fuera de `internal/app`.
- Las elecciones previas al plan entran como datos (ticket, rama origen opcional, commits opcionales, destino) y recorren las mismas pantallas y handlers que las teclas. Sin `--commits` se toman los commits preseleccionados. Una eleccion imposible es un error que nombra lo que falta: varias ramas origen sin `--source`, destino desconocido, commit desconocido, ambiguo, merge o ya aplicado.
- Resultado: una funcion pura convierte el modelo en `status` (`planned`, `delivered`, `delivered_without_pr`, `held`, `validation_failed`, `canceled`, `aborted`, `error`), `ticket`, `target`, `org`, `promotionBranch`, `commits`, `warnings`, `steps` (la linea de tiempo de HU-024), `screen`, `holdReason`, `allowedActions`, `requires`, `conflictedFiles`, `runId`, `jobId`, `prUrl`, `compareUrl`, `reportPath`, `branch` y `error`; los modos sueltos anaden `mode`, `packageXmlPath`, `destructiveChangesPath`, `package` y `validation`. Los nombres JSON son estables.
- Codigos de salida: 0 `planned` y `delivered`; 2 `held`; 3 `validation_failed`, `canceled` y `aborted`; 4 `delivered_without_pr`; 1 `error`.
- `promote` sin `--yes` es `plan`. Con `--yes` confirma el plan y el piloto de HU-024 avanza hasta la PR o hasta la primera parada. Antes de cualquier efecto rechaza un destino cuyo modo es manual, una promocion del mismo ticket y destino con un run en vuelo y un repositorio con un cherry-pick en curso.
- `resume` reconstruye el run en la pantalla donde se detuvo, aplica la accion con la tecla de esa pantalla y sigue hasta la siguiente espera. Acciones por pantalla: colision de rama `reuse`, `recreate`, `abort`; conflicto `continue`, `abort`; verificacion, cola, validacion exitosa, push y PR `continue`; package `continue`, o `override` si esta vacio; delta fallido, validacion que no arranco, validacion fallida o cancelada, ninguna. Sin `--action` imprime el resultado y las acciones permitidas. `requires` nombra el flag sin el que una accion permitida se rechaza: `--confirm-recreate` en la colision de rama y `--allow-unvalidated` en el push de un run sin validacion exitosa.
- Reanudacion desde cualquier parada (amplia HU-013): `run.json` gana los campos opcionales `holdPoint`, `sourceBranch`, `commitSubjects`, `reused`, `pushed`, `emptyOverride`, `packageXmlPath`, `destructiveChangesPath`, `originalBranch`, `branchHead` y `blocker`. El run se reconstruye volviendo a ejecutar los pasos que no deciden nada (verificacion, delta, consulta de cola, lectura del reporte, datos de la PR). Una colision de rama crea un registro para poder retomarla; cancelarla lo borra. El historial de la TUI marca estos runs con `En pausa: <donde>` y `enter` los retoma. La oferta de reanudacion al arrancar no cambia.
- Una reanudacion no produce ningun efecto externo hasta que se pulsa una tecla: ni push, ni PR, ni comentario de validacion, ni validacion. El piloto de un run retomado vuelve en pausa. Leer el reporte del job para reconstruir una pantalla no guarda otro `report-NNN.json`.
- Un run cortado mientras su validacion corria se retoma por su job: `run.json` guarda `branchHead` al lanzar la validacion y la reanudacion se rechaza si la rama cambio. Con `resume` el piloto queda en pausa: sin `--action` el comando solo espera el resultado y se detiene en el. En la TUI un run automatico retomado asi sigue avanzando solo, como antes.
- El motivo de una parada sobrevive a la reanudacion: si la pantalla reconstruida tiene un bloqueo propio (push fallido, creacion de la PR fallida, consulta de cola fallida, package vacio, run sin validacion exitosa), `holdReason` es ese bloqueo. El push y la PR fallidos se guardan en `blocker`.
- Una reutilizacion sin nada nuevo que aplicar, cuando la rama ya tiene un run anterior, continua ese run y descarta el registro de la colision; el registro de la colision es el del run solo cuando no hay run anterior.
- Una reanudacion se rechaza, sin tocar el registro, si la rama de promocion ya no existe, si ya no apunta al commit en el que el run la dejo (`branchHead`), si hay cambios sin confirmar y hace falta cambiar de rama, o si no se puede leer el reporte del job.
- Conflictos: `promote` sale con codigo 2 y `conflictedFiles`; el agente edita los ficheros en el repositorio, hace `git add` y ejecuta `resume --action continue`, que se rechaza mientras queden ficheros sin resolver o con marcas de conflicto, con la misma regla que habilita la tecla de la TUI. Durante un cherry-pick en curso solo se aceptan cambios en los ficheros del commit que se esta aplicando.
- Seguridad: no hay comando ni accion de quick deploy; las confirmaciones tecleadas (`DESPLEGAR`, `CANCELAR`, `BORRAR`) no se exponen; `recreate` exige ademas `--confirm-recreate`, y funciona tambien desde la rama que borra (vuelve antes a la rama en la que empezo el run); `continue` en el push de un run sin validacion exitosa exige `--allow-unvalidated`; `resume --action` se rechaza si el destino del run es ahora manual; `resume` no retoma un run de `delta` ni de `validate`; un comando a la vez por repositorio con el lock `.deploydeck/lock`, liberado en toda salida, incluidos errores e interrupciones.
- Arbol de trabajo: un comando sin terminal no ejecuta la salida de la TUI. Mientras un run esta detenido el repositorio se queda en la rama de promocion; cuando termina, vuelve a la rama en la que estaba al empezar. El resultado informa la rama (`branch`).
- `delta` y `validate` ejecutan los modos sueltos de HU-018; `runs list` y `runs show` leen `.deploydeck/runs` sin modificarlo.
- Guia para agentes en `docs/AGENTES.md`, seccion en el README y nota en `docs/ARQUITECTURA.md`.
- Fuera de alcance: quick deploy, cancelar una validacion, borrar la rama de un run, limpieza de ramas y re-promocion (HU-016) siguen solo en la TUI. No hay accion de reintento ni lock con espera.

### Criterios De Aceptacion

- Dado un repositorio con un ticket y un destino configurado, cuando se ejecuta `plan --json`, entonces el resultado tiene `status: "planned"`, los commits, la rama y la org, el codigo de salida es 0 y no existe ninguna rama, run ni push nuevos.
- Dado `promote` sin `--yes`, entonces el resultado es el de `plan` y no cambia nada.
- Dado un destino automatico y una promocion limpia con `gh` autenticado, cuando se ejecuta `promote --yes`, entonces termina con `delivered`, `prUrl` y codigo 0, tras un unico push y una unica PR.
- Dado `gh` sin autenticar, entonces termina con `delivered_without_pr` y codigo 4.
- Dado un destino cuyo modo es manual, cuando se ejecuta `promote --yes`, entonces falla con `target "<B>" is manual (automation.mode); promote it from the TUI or set it to auto` y no crea nada.
- Dado un cherry-pick con conflicto, entonces `promote --yes` sale con codigo 2, `screen: "cherry_pick_conflict"`, `allowedActions: ["continue", "abort"]` y los ficheros en `conflictedFiles`; `resume --action continue` con ficheros sin resolver falla sin cambiar nada; tras resolverlos y hacer `git add`, continua.
- Dado un conflicto y un fichero ajeno modificado, cuando se ejecuta `resume`, entonces falla con `uncommitted changes outside the cherry-pick in progress: <ficheros>; commit, stash or discard them first`.
- Dada una rama de promocion existente, entonces `promote --yes` sale con codigo 2 en `branch_collision` con `reuse`, `recreate` y `abort`; `recreate` sin `--confirm-recreate` falla sin tocar la rama; `abort` termina con `aborted`, codigo 3, y deja la rama y su PR intactas.
- Dada una accion que la pantalla no ofrece, entonces `resume` falla con `action "<A>" is not allowed on the <screen> screen; allowed actions: <lista>` y el run no cambia.
- Dado un package vacio, cuando se aplica `override`, entonces solo se acepta el package: la cola se consulta y una parada `queue` configurada sigue deteniendo el run.
- Dado un run detenido en cualquier parada, cuando se ejecuta `resume` sin `--action`, entonces se imprime el mismo `screen` con sus acciones, el codigo es 2 y no hubo push, PR, comentario ni validacion.
- Dado un run detenido cuya rama fue recreada o ampliada por otro run, cuando se retoma, entonces se rechaza con `run <id> no longer matches branch <b>: the branch changed after this run stopped; start a new promotion` y no se pushea nada.
- Dado un `run.json` anterior a esta historia, entonces carga igual y solo es reanudable como antes.
- Dado un comando en ejecucion, cuando se lanza otro en el mismo repositorio, entonces el segundo falla nombrando al proceso que tiene el lock; tras un error o una interrupcion el lock queda liberado.
- Dado cualquier estado y cualquier accion, entonces no se ejecuta ningun quick deploy ni se alcanza una confirmacion tecleada.
- Dado `--json`, entonces la salida estandar contiene un unico documento JSON, tambien en los errores, en los errores de flags y en los de argumentos (`plan extra --json`, `runs show --json`).
- Dado un `promote --yes` interrumpido mientras la validacion corria, cuando se ejecuta `resume --run ID` sin `--action`, entonces el comando espera el resultado, termina `held` en `succeeded` con `continue` y no hubo push ni PR; `--action continue` entrega el run. Si la rama recibio un commit entre medias, se rechaza con el mensaje de rama cambiada.
- Dado un run detenido en el resultado, en la confirmacion del push o en la PR, cuando se ejecuta `resume` sin `--action`, entonces el directorio del run tiene los mismos ficheros que antes.
- Dado un run detenido que dejo el repositorio en su rama de promocion y una nueva promocion que colisiona con ella, cuando se responde `recreate --confirm-recreate`, entonces la rama se borra y se crea de nuevo y el run continua.
- Dado un push fallido, una creacion de PR fallida, una consulta de cola fallida, un package vacio o un run sin validacion exitosa, cuando se ejecuta despues `resume` sin `--action`, entonces `holdReason` nombra ese bloqueo.
- Dado un run de `delta` o de `validate`, cuando se ejecuta `resume`, con o sin `--action`, entonces falla con `run <id> is a standalone <mode> run; it cannot be resumed` y no cambia nada.
- Dada una reutilizacion sin nada nuevo sobre una rama con un run anterior, entonces ese run continua, no queda un segundo registro y el run no se puede entregar dos veces.
- Dado un conflicto retomado, entonces `commits` trae el asunto de cada commit.
- Dado un run detenido en el push sin validacion exitosa, cuando se ejecuta `resume --action continue` sin `--allow-unvalidated`, entonces falla con `action "continue" pushes the branch <b>, which this run did not validate: confirm it with --allow-unvalidated` y no cambia nada; con el flag, pushea. `requires` trae `["--allow-unvalidated"]` ahi y `["--confirm-recreate"]` en una colision, y no aparece en ninguna otra parada.
- Dado un run detenido cuyo destino es ahora manual, cuando se ejecuta `resume --action continue`, entonces falla con `target "<B>" is manual (automation.mode); promote it from the TUI or set it to auto` y no cambia nada; sin `--action` se imprime el resultado.
- Dado `doctor` o `release status` sin `--json`, entonces su salida y su codigo son identicos a los anteriores a esta historia.

### Test E2E

- Harness: repositorio git temporal con remoto bare local, binario conducido por sus comandos (`plan`, `promote`, `resume`, `delta`, `validate`, `runs`) con `sf` y `gh` falsos; modelo conducido por `internal/headless` con mensajes y comandos falsos.
- Seed: `feature/PROJ-1` con dos commits, destinos `UAT` y `QA`, `automation.mode: auto`; variantes con conflicto, con la rama de promocion ya creada y con `automation.stops`.
- Asserta: `status`, `screen`, `allowedActions` y codigo de salida por caso; JSON como unica salida; numero de pushes y de PRs; rama en la que queda el repositorio; contenido de `run.json` (`holdPoint`, `branchHead`, `originalBranch`); lock liberado.
- Variantes: sin `--yes`, destino manual, run en vuelo, sin `gh`, validacion fallida, conflicto con y sin resolver, cambios ajenos durante un conflicto, colision con cada accion, `recreate` con y sin su flag, promocion parcial, package vacio con parada de cola, cada parada de `automation.stops` retomada una a una, rama recreada o ampliada por otro run, registro sin `branchHead`, colision cuya rama desaparecio, cancelacion por contexto, lock tomado por otro proceso, errores de flags con `--json`, modos sueltos, `runs list` y `runs show`, `doctor --json` y `release status --json`.
- En CI: si (los tests que usan un `git` real se saltan con `-short`).

## Orden De Implementacion Recomendado

1. HU-001 - Validar prerequisitos locales.
2. HU-002 - Buscar commits por ticket.
3. HU-003 - Seleccionar commits manualmente.
4. HU-004 - Seleccionar destino y sandbox.
5. HU-005 - Crear rama temporal.
6. HU-006 - Ejecutar cherry-pick controlado (incluye verificacion post-pick).
7. HU-007 - Generar delta package.
8. HU-008 - Resumir package XML y destructive changes.
9. HU-010 - Ejecutar validacion Salesforce async.
10. HU-011 - Mostrar progreso en vivo.
11. HU-013 - Guardar historico y reanudar runs.
12. HU-016 - Re-promocionar ticket entre ambientes.
13. HU-009 - Consultar cola de despliegues.
14. HU-012 - Cancelar validacion propia.
15. HU-014 - Preparar push y PR.
16. HU-017 - Limpieza de ramas y runs.
17. HU-019 - Pipeline de release de DeployDeck.
17b. HU-020 - Deploy a entorno sin gate desde el resultado.
17c. HU-021 - Tablero de release (solo lectura).
17d. HU-022 - Autenticacion con Jira.
17e. HU-023 - Estado de Jira en el tablero de release.
17f. HU-024 - Promocion automatica hasta la PR.
17g. HU-025 - CLI para agentes de IA.
18. HU-018 - Modos standalone (futuro).
19. HU-015 - Quick deploy opcional (futuro).

## Estimacion Orientativa

Tallas: S = 1-2 dias, M = 3-5 dias, L = 1-2 semanas (una persona, sin pulir UI mas alla del mockup). Pendiente de refinar en equipo.

| HU | Titulo | Fase | Talla |
| --- | --- | --- | --- |
| HU-001 | Prerequisitos + doctor | MVP Git | M |
| HU-002 | Buscar commits (equivalencia, topo-order) | MVP Git | L |
| HU-003 | Seleccion con dependencias | MVP Git | M |
| HU-004 | Destino y sandbox | MVP Git | S |
| HU-005 | Rama temporal | MVP Git | S |
| HU-006 | Cherry-pick controlado + verificacion | MVP Git | L |
| HU-007 | Delta package (+ spike multi source-dir) | Delta | M |
| HU-008 | Resumen package | Delta | M |
| HU-010 | Validacion async | Validacion | M |
| HU-011 | Progreso en vivo | Validacion | L |
| HU-013 | Historico y reanudacion | Productizacion | M |
| HU-016 | Re-promocion entre ambientes | Productizacion | M |
| HU-009 | Cola de deploys | Cola | M |
| HU-012 | Cancelar job propio | Cola | S |
| HU-014 | Push y PR | Productizacion | S |
| HU-017 | Limpieza de ramas y runs | Productizacion | S |
| HU-019 | Pipeline de release | Productizacion | M |
| HU-020 | Deploy sin gate desde el resultado | Productizacion | S |
| HU-021 | Tablero de release (solo lectura) | Productizacion | M |
| HU-022 | Autenticacion con Jira | Productizacion | M |
| HU-023 | Estado de Jira en el tablero de release | Productizacion | M |
| HU-024 | Promocion automatica hasta la PR | Productizacion | M |
| HU-025 | CLI para agentes de IA | Productizacion | L |
| HU-018 | Modos standalone | Futuro | M |
| HU-015 | Quick deploy | Futuro | S |

Total orientativo del alcance de la epica (sin las dos historias de fase Futuro): 10 a 14 semanas de una persona.

## Definicion De Ready Para Cada Historia

- Tiene objetivo claro.
- Tiene criterios de aceptacion verificables.
- Tiene dependencias identificadas.
- Tiene comandos externos definidos si aplica.
- Tiene mockup si impacta la TUI.
- Tiene impacto en datos persistidos identificado si aplica.

## Definicion De Done Para Cada Historia

- Codigo implementado.
- Tests unitarios donde aplique.
- Test e2e de la HU en verde, con el harness definido en su subseccion `Test E2E` (repo git temporal, `sf`/`gh` falso o alias local segun aplique).
- Errores externos manejados.
- Logs o raw output guardados si aplica.
- Pantalla TUI implementada si corresponde.
- Documentacion actualizada.
- Validacion manual ejecutada en escenario representativo.

## Indice De Tests E2E

Regla del proyecto: cada HU nace con su test (ver la subseccion `Test E2E` de cada historia). Leyenda de harness: `temp` = repo git temporal; `sgd` = + `sfdx-git-delta` real; `sf-fake` = `exec` falso con JSON enlatado; `alias` = org real en local via `DEPLOYDECK_E2E_ORG`; `fs` = fixtures de filesystem; `gh-fake` = `gh` falso; `jira-fake` = servidor Jira falso (`httptest`) + almacen de credenciales en memoria.

| HU | Harness | Verifica (resumen) | CI |
| --- | --- | --- | --- |
| HU-001 | temp + sf-fake | prereqs y exit code del doctor | si |
| HU-002 | temp | commits por ticket, equivalencia, topo-order | si |
| HU-003 | temp | dependencias por fichero y bloqueos de seleccion | si |
| HU-004 | fs + temp + sf-fake | resolucion de destino y sandbox | si |
| HU-005 | temp | rama temporal parte de origin/target | si |
| HU-006 | temp | picks == origen, conflicto, vacio, abort | si |
| HU-007 | temp + sgd | package.xml y destructiveChanges correctos | si |
| HU-008 | fs | conteo por tipo y metadata sensible | si |
| HU-009 | sf-fake / alias | cola ordenada, job propio, permisos | parcial |
| HU-010 | sf-fake / alias | jobId, destructive, tests, run persistido | parcial |
| HU-011 | sf-fake / alias | polling a terminal, errores, reanudable | parcial |
| HU-012 | sf-fake / alias | cancelar solo el job propio | parcial |
| HU-013 | fs + temp + sf-fake | historico y reanudacion (git y job) | si |
| HU-014 | temp + gh-fake | push y PR con y sin gh | si |
| HU-015 | fs + sf-fake / alias | elegibilidad de quick deploy (futuro) | parcial |
| HU-016 | temp + fs | re-promocion por patch-id y SourceRunID | si |
| HU-017 | temp + fs | restaurar rama, limpiar huerfanas, retencion | si |
| HU-018 | temp + sgd / sf-fake / alias | modos delta y validacion standalone (futuro) | parcial |
| HU-019 | CI + goreleaser | build/test en PR y snapshot de release | si |
| HU-020 | fs + sf-fake | deploy desde el resultado en entorno sin gate | si |
| HU-021 | temp | tablero de release, detalle por ticket y errores, sin escrituras | si |
| HU-022 | fs + jira-fake | login, logout y status de Jira; chequeo no bloqueante en doctor | si |
| HU-023 | temp + jira-fake | estado de Jira, avisos y proxima release en el tablero; Jira nunca lo hace fallar | si |
| HU-024 | gh-fake | piloto automatico: paradas, push y PR sin teclas, linea de tiempo | si |
| HU-025 | temp + sf-fake + gh-fake | comandos para agentes: plan, promote, resume por parada, codigos de salida, lock | si |
