# LeDueVie

Programma libero di MBStudio91 per usare due connessioni internet insieme, per esempio il Wi‑Fi di casa e il 4G del telefono, su macOS, Linux e Windows.

LeDueVie è un progetto indipendente con codice suo, scritto da zero. Non ha legami con Speedify o Connectify e non usa il loro codice.

## Cosa fa

Sul computer gira un piccolo proxy locale. Ogni volta che un'app apre una connessione, LeDueVie sceglie la linea e lega quella connessione all'interfaccia giusta:

- **BILANCIA**: le connessioni nuove si dividono tra le linee in base al peso che dai a ciascuna (da 1 a 10). Pagine web, download multipli, sincronizzazioni e app che aprono più connessioni insieme usano tutte e due le linee.
- **RISERVA**: tutto passa dalla linea principale. Se cade, le connessioni nuove partono subito sull'altra.
- **STESSO SITO, STESSA LINEA**: per 10 minuti ogni sito resta sulla linea che ha usato la prima volta. Banche e login spesso chiudono la sessione se l'indirizzo cambia a metà.

Altri dettagli:

- ogni 3 secondi controlla che ogni linea risponda; dopo due controlli falliti la segna GIÙ e chiude le connessioni rimaste su quella linea, così le app le riaprono subito sull'altra;
- se una linea tarda più di 0,9 secondi a collegarsi, prova anche l'altra e tiene la prima che risponde;
- i nomi dei siti si risolvono con DNS mandati dalla stessa linea (1.1.1.1, 9.9.9.9, 8.8.8.8), così la linea 4G non dipende dal DNS del router Wi‑Fi;
- un pannello nel browser mostra le linee con LED, velocità, ping, connessioni aperte e i comandi.

## Cosa non può fare (senza un server)

Per sommare la banda dentro una singola connessione, o per spostare una diretta già avviata da una linea all'altra senza interruzioni, serve un server su internet che riceve i pacchetti dalle due linee e li ricompone. LeDueVie non usa server. Quindi:

- un singolo download o upload usa una linea sola. Va più veloce se il programma apre più connessioni insieme (molti download manager e servizi cloud lo fanno);
- se una linea cade durante una videochiamata, la chiamata si interrompe e l'app si ricollega sull'altra linea;
- le app che ignorano il proxy di sistema seguono la linea principale di sistema. Le app che usano UDP (QUIC, giochi, molte videochiamate) non passano dal proxy SOCKS5 di questa versione.

## Le due linee: come collegarle

Il Wi‑Fi del computer si collega a una rete alla volta. Non può stare sul router di casa e sull'hotspot Wi‑Fi del telefono insieme. Il 4G deve arrivare in un altro modo:

- telefono collegato col **cavo USB** con l'hotspot attivo (iPhone: Impostazioni > Hotspot personale; Android: Tethering USB);
- **chiavetta 4G/5G USB**;
- hotspot via **Bluetooth** (più lento);
- secondo adattatore Wi‑Fi USB collegato all'hotspot del telefono.

Su Mac non serve cambiare l'ordine dei servizi in Impostazioni di Sistema > Rete: LeDueVie usa le due linee comunque.

## Installazione

Scarica il file per il tuo sistema dalla pagina **Releases** del repository, oppure da **Actions** > ultima build > Artifacts.

### macOS (Intel e Apple Silicon, macOS 11 o successivo)

1. Apri `LeDueVie-macOS-universale.zip` e trascina **LeDueVie** in Applicazioni.
2. Aprila. Se la build non è firmata con Developer ID, macOS la blocca la prima volta: clic destro > Apri, oppure Impostazioni di Sistema > Privacy e sicurezza > Apri comunque.
3. Si apre il pannello nel browser su `http://127.0.0.1:9191`. L'app non ha icona nel Dock: per riaprire il pannello basta aprire di nuovo l'app (o tenere il pannello nei segnalibri).
4. Premi **PROXY DI SISTEMA** per far passare Safari, Chrome e le altre app da LeDueVie. macOS può chiedere la password di amministratore.

Il registro è in `~/Library/Logs/MBStudio91/LeDueVie.log`, la configurazione in `~/Library/Application Support/MBStudio91/LeDueVie/`.

### Linux (amd64 e arm64)

```sh
tar xzf LeDueVie-linux-amd64.tar.gz
cd LeDueVie-linux-amd64
./install.sh
leduevie
```

`install.sh` copia il programma in `/usr/local/bin` e gli dà il permesso `cap_net_raw`, che serve per legare le connessioni a un'interfaccia (`SO_BINDTODEVICE`). Senza quel permesso le connessioni falliscono. Il pulsante PROXY DI SISTEMA funziona su GNOME (gsettings). Su altri desktop imposta a mano proxy HTTP `127.0.0.1:8118` o SOCKS5 `127.0.0.1:1080`.

### Windows 10 e 11 (x64 e ARM64)

1. Estrai `LeDueVie-windows-amd64.zip` e avvia `LeDueVie.exe`. Non apre finestre di console: si apre solo il pannello nel browser.
2. SmartScreen può avvisare perché il programma non è firmato: Ulteriori informazioni > Esegui comunque.
3. **PROXY DI SISTEMA** scrive le impostazioni proxy dell'utente (le stesse di Impostazioni > Rete e Internet > Proxy), usate da Edge, Chrome e dalla maggior parte delle app. Non servono permessi di amministratore.

Il registro è in `%LOCALAPPDATA%\MBStudio91\LeDueVie\leduevie.log`.

## Uso senza proxy di sistema

Si può indicare il proxy solo nelle app che ti interessano:

- SOCKS5: `127.0.0.1:1080` (con risoluzione dei nomi dal proxy, `socks5h`)
- HTTP/HTTPS: `127.0.0.1:8118`

Esempio: `curl -x socks5h://127.0.0.1:1080 https://example.com`

Il proxy ascolta solo sul computer stesso (127.0.0.1): gli altri dispositivi della rete non lo vedono.

## Opzioni da riga di comando

```
leduevie -no-browser     non apre il pannello
leduevie -sysproxy       attiva subito il proxy di sistema
leduevie -config FILE    usa un altro file di configurazione
leduevie -version
```

Porte, server DNS e durata di STESSO SITO si cambiano nel file `config.json`.

## Come funziona dentro

- Go, solo libreria standard, nessuna dipendenza esterna.
- Legame della connessione all'interfaccia: `IP_BOUND_IF` su macOS, `SO_BINDTODEVICE` su Linux, `IP_UNICAST_IF` su Windows. Tutti e tre i sistemi tengono una via d'uscita per ogni interfaccia, quindi la connessione esce dalla linea scelta anche se non è la principale.
- Scelta in BILANCIA: vince la linea con il valore più basso di (connessioni aperte + 1) / peso.
- Pannello: HTML con lo stile hardware MBStudio91, servito dal programma stesso. Le richieste che cambiano qualcosa vogliono un'intestazione propria e l'indirizzo 127.0.0.1, così una pagina web qualsiasi non può comandare LeDueVie.

## Compilare

La compilazione avviene su GitHub Actions (`.github/workflows/build.yml`) a ogni push su `main`: prove, poi app macOS universale, Linux e Windows come artifact. Con un tag `v*` (per esempio `v0.1.0`) i file finiscono anche in una Release.

Per firmare e notarizzare l'app Mac aggiungi questi segreti al repository: `MACOS_CERT_P12` (certificato Developer ID Application in base64), `MACOS_CERT_PASSWORD`, `APPLE_ID`, `APPLE_TEAM_ID`, `APPLE_APP_PASSWORD` (password specifica per app). Senza segreti l'app viene firmata ad hoc.

In locale:

```sh
go test ./...                 # le prove di integrazione girano solo su Linux con root
go build -o leduevie .
```

## Licenze

Codice: MIT (vedi `LICENSE`). Font del pannello: Bebas Neue e Antonio, SIL Open Font License 1.1 (`licenses/`).
