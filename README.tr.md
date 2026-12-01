<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/glabby-logotype-white.png">
    <img src="assets/brand/glabby-logotype-black.png" alt="glabby" width="300">
  </picture>
</p>

<p align="center"><b>GitLab için klavye odaklı bir terminal arayüzü.</b></p>

<p align="center">
  <a href="https://gitlab.com/yagizkambak/glabby/-/releases"><img src="https://img.shields.io/gitlab/v/release/yagizkambak%2Fglabby?sort=semver&label=release&color=FC6D26" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/go-1.27-00ADD8" alt="Go 1.27">
  <img src="https://img.shields.io/badge/platform-linux%20%7C%20macOS%20%7C%20windows-555" alt="Linux, macOS and Windows">
</p>

<p align="center">
  <a href="#kurulum">Kurulum</a> ·
  <a href="#token">Token</a> ·
  <a href="#temalar">Temalar</a> ·
  <a href="#telemetri">Telemetri</a> ·
  <a href="README.md">English</a>
</p>

glabby, gün boyu açık tuttuğunuz GitLab sayfalarını tek bir terminalde toplar: pipeline'lar ve grafikleri, canlı job logları, merge request'ler, deployment'lar, paketler ve container imajları. Klavyeden ayrılmadan hem okur hem işlem yaparsınız.

<p align="center"><img src="assets/screenshots/graph.png" alt="glabby'de başarısız bir pipeline: stage'ler, seçili job, zaman çizelgesi ve ayrıntıları" width="860"></p>

## Neden glabby

- **Pipeline tek bakışta.** Stage ya da needs grafiği, bir job'un neyi beklediği ve onu neyin beklediği, kuyruk ve çalışma süreli zaman çizelgesi, upstream/downstream pipeline'lar ve bir tuş ötede canlı log.
- **Okuduğunuz yerde işlem.** Pipeline başlatın, retry/cancel/play yapın, MR onaylayıp merge edin, deployment'ı geri alın. Yazma işlemleri önce onay ister ya da form açar; salt okunur token'da kapalıdır (`[ro]`).
- **API'ye dikkatli.** Yalnızca en üstteki ekran yoklar; rate limit azaldıkça yoklama yavaşlar. Tek GraphQL sorgusu birçok REST isteğinin yerini alır.
- **Birden çok sunucu, tek araç.** gitlab.com ve kendi sunucularınız için kubectl tarzı context'ler.
- **Güvenilmeyen metne hazır.** Job logları, adlar ve mesajlar çizilmeden önce temizlenir; terminalinize kaçış dizisi gönderemez. Bkz. [SECURITY.md](SECURITY.md).

## Neler yapabilirsiniz

| Ekran | Komut | Ne işe yarar |
| --- | --- | --- |
| Pipeline'lar | `:pipelines` (`pl`) | listele, ara, başlat, retry, cancel; `enter` grafiği, zaman çizelgesini ve job loglarını açar |
| Merge request'ler | `:merge_requests` (`mr`) | pipeline, onay ve merge durumu; onay, merge, rebase, draft |
| Environment'lar | `:environments` (`env`) | son deployment'lar; onay, ret, rollback, durdurma |
| Job'lar | `:jobs` (`j`) | duruma göre son 100 job; retry, cancel, play, artifact indirme |
| Zamanlamalar | `:schedules` (`sch`) | okunur cron ve geri sayım; şimdi çalıştır, aç/kapat |
| Runner'lar | `:runners` (`rn`) | proje ve grup runner'ları ve job'ları; duraklat/devam ettir |
| Paketler | `:packages` (`pkg`) | sürümler, dosyalar, checksum'lar, kurulum komutları, indirme |
| Container imajları | `:registry` (`cr`) | depolar ve etiketler; etikete ya da digest'e göre `docker pull` kopyalama |
| Projeler, context'ler | `:projects`, `:contexts` | proje ya da sunucu değiştirme |
| Temalar | `:theme` | canlı önizlemeli 18 tema, biri renk körlüğüne uygun |
| Rate limit, hakkında | `:ratelimit`, `:about` | API bütçesi; sürüm, oturum ve kopyalanabilir tanılama |

## Kurulum

[Release sayfasından](https://gitlab.com/yagizkambak/glabby/-/releases) sisteminize uygun arşivi indirin (linux, darwin, windows; amd64, arm64), `checksums.txt` ile karşılaştırın ve `glabby` ikilisini `PATH` içinde bir yere koyun. İkililer imzalı değildir; macOS'ta `xattr -d com.apple.quarantine glabby` gerekebilir.

Go ile kurmak için (Go 1.27 gerekir):

```bash
go install gitlab.com/yagizkambak/glabby/cmd/glabby@latest
```

Kaynaktan derlemek için:

```bash
make build        # bin/glabby
```

Docker ile:

```bash
docker build -t glabby .
docker run -it --rm -e GITLAB_TOKEN -e GITLAB_HOST \
  -v ~/.config/glabby:/home/app/.config/glabby:ro \
  glabby --no-telemetry
```

Önce ana makinede bir context oluşturun (aşağıya bakın); container onu okur ve içinde keyring yoktur. Kendi barındırdığınız sunucu için `GITLAB_HOST` da gerekir. Mount edilen dizin yoksa Docker onu root olarak oluşturur ve uygulama okuyamaz.

## Gereksinimler

- gitlab.com ya da kendi barındırdığınız GitLab (CE veya EE). Eski bir sunucunun bilmediği alanlar gösterilmez; onaylar GitLab sürümüne bağlıdır.
- UTF-8 terminal; temalar koyu arka plan içindir.
- glabby `glab`'ın yerini almaz ve ona ihtiyaç duymaz; onun girişini kullanabilir.

## Hızlı başlangıç

1. [Token](#token) oluşturun.
2. Bir context tanımlayın ve token'ı kaydedin:

```bash
glabby config set-context work --host gitlab.com --project group/project
printf '%s\n' "$TOKEN" | glabby config set-token work
glabby config use-context work
```

3. Arayüzü açın:

```bash
glabby
```

Kök bayraklar: `--context`, `--project`, `--debug`, `--config`, `--no-bell` (pipeline/job bitince terminal zilini kapatır, bildirim yine gösterilir).

Proje `--project` ile, context'te ya da çalıştığınız dizindeki git remote'undan bulunamazsa uygulama proje seçiciyle açılır. Grup ağacında gezinip ya da `/` ile arayıp bir proje seçin; `s` seçili projeyi context'in varsayılanı olarak kaydeder. Son açılan projeler seçicinin başında listelenir (`$XDG_STATE_HOME/glabby/recent.json`). Proje seçiciye her zaman `:projects` (kısaca `:proj`) ile dönebilirsiniz.

<a id="token"></a>

## Token

Uygulama GitLab'a bir Personal Access Token (PAT) ile bağlanır.

1. GitLab'da sağ üstteki avatarınıza tıklayın, **Edit profile** deyin.
2. Sol menüden **Access Tokens** sayfasını açın (User Settings → Access Tokens).
3. **Add new token** deyin ve bir ad verin (örnek: `glabby`).
4. **Expiration date** alanını doldurun. Kısa bir süre seçmek güvenlidir (örnek: 90 gün); süre dolunca yeni token üretip tekrar kaydedin.
5. Scope seçin:
   - `read_api`: yalnızca okuma (üst çubukta `[ro]` rozeti görünür, yazma kısayolları pasif kalır).
   - `api`: okuma ve yazma (yeni pipeline başlatma, retry/cancel/play işlemleri için gerekir).
6. **Create personal access token** deyin ve token'ı hemen kopyalayın. Sayfa kapanınca bir daha gösterilmez.
7. Token'ı kaydedin. Token komut satırı argümanı olarak verilmez, standart girdiden okunur:

```bash
printf '%s\n' "$TOKEN" | glabby config set-token work
```

Token şu sırayla aranır:

1. `GITLAB_TOKEN` ortam değişkeni (`GITLAB_HOST` context'in host'uyla eşleşiyorsa; `GITLAB_HOST` boşsa yalnızca `gitlab.com` için geçerlidir, kendi barındırdığınız sunucular için `GITLAB_HOST` değişkenini de ayarlayın).
2. İşletim sistemi anahtarlığı (keyring), `config set-token` ile kaydedilir. Token, context'in host'una bağlı saklanır; host değişirse token kullanılmaz ve `config set-token` ile yeniden kaydetmeniz gerekir.
3. `glab` yapılandırması (`GLAB_CONFIG_DIR` ya da `~/.config/glab-cli/config.yml`). `glab auth login` yaptıysanız ek bir şey gerekmez.

**glab OAuth notu:** `glab auth login` (web girişi) kısa ömürlü bir OAuth token üretir ve yaklaşık 2 saat sonra geçersiz olur. Kalıcı kullanım için PAT en kararlı seçimdir.

**WSL notu:** WSL'de keyring çoğu zaman kilitlidir ve `config set-token` hata verir. Bu durumda `GITLAB_TOKEN` ortam değişkenini kullanın ya da `glab auth login` ile giriş yapın.

**Docker notu:** Container içinde keyring yoktur. Token'ı `-e GITLAB_TOKEN` ile geçirin (değeri komut satırına yazmayın, önce kabuğunuzda `export` edin).

## Context yönetimi

```bash
glabby config get-contexts
glabby config current-context
glabby config set-context NAME --host HOST [--project PATH] [--registry-host HOST] [--poll-interval 10s]
glabby config use-context NAME
glabby config set-token NAME
glabby config delete-context NAME
```

Tek seferlik geçiş için `--context NAME` bayrağını kullanın. Arayüz açıkken aktif context üst çubukta renkli bir rozet olarak görünür; `:contexts` (kısaca `:ctx`) ile uygulamadan çıkmadan başka bir context'e geçebilir ya da varsayılanı kaydedebilirsiniz.

Kendi barındırdığınız sunucuda image'lar GitLab'in bildirdiği adresten farklı bir adla çekiliyorsa (ör. registry başka portta ya da bir proxy/önek arkasındaysa), context'e `registry_host` ekleyin; gösterilen ve kopyalanan her image adresinin host kısmı bununla değişir. Biçim `host[:port][/önek]`; host `.` ya da port içermeli (ya da `localhost` / köşeli parantezli IPv6 olmalı), çünkü Docker noktasız adı Docker Hub kullanıcı alanı sayar. YAML dosyasına elle yazılan IPv6 değeri tırnak içinde olmalıdır (`registry_host: "[::1]:5050"`). Boş değer ayarı siler:

```bash
glabby config set-context corp --host gitlab.corp --registry-host registry.corp:5050/mirror
glabby config set-context corp --registry-host ""
```

## Artifact indirme

Pipeline grafiğinde, `:jobs` ekranında ya da job logunda `d` job'un artifact dosyalarını listeler; `enter` seçili dosyayı indirir. Salt okunur token yeterlidir. İndirme ilerlemesi üst çubukta görünür; sürerken `d` iptal etmeyi önerir, uygulamadan çıkmak da iptal eder. Yarım dosya kalmaz, var olan dosyanın üzerine yazılmaz. İki anahtar config dosyasında ayarlanır:

```yaml
download_dir: ~/Downloads        # varsayılan: XDG_DOWNLOAD_DIR, yoksa ~/Downloads
download_max_size: 2GiB          # bundan büyük dosya indirilmez; "500MiB" ya da bayt
```

WSL'de Windows'un İndirilenler klasörünü kullanmak için: `download_dir: /mnt/c/Users/<ad>/Downloads`. Yol mutlak olmalı ya da `~/` ile başlamalıdır. Elle yazılan dizin yoksa indirme başlamaz; geçersiz bir `download_max_size` açılışta hata verir.

Dosya uzantısı izin listesinde değilse (ör. `.lnk`, `.exe`) dosya `.bin` olarak kaydedilir.

## Temalar

Varsayılan renk paleti `charcoal-orange`'dır (GitLab Pajamas renkleri). Diğer temalar: `classic` (eski `default` paleti), `ocean-depths`, `sunset-boulevard`, `forest-canopy`, `modern-minimalist`, `golden-hour`, `arctic-frost`, `desert-rose`, `tech-innovation`, `botanical-garden`, `midnight-galaxy`, `indigo-night`, `deep-blue`, `pine-green`, `berry-red`, `aqua-signal`, `color-safe` (renk körlüğüne uygun). Temalar koyu terminaller için ayarlanmıştır; arka planı terminaliniz belirler.

Seçim sırası: `--theme NAME` bayrağı, sonra config dosyasındaki `theme:` anahtarı, sonra varsayılan tema `charcoal-orange` (`default` adı da bu temayı gösterir). Bilinmeyen bir `--theme` değeri hata verir; config'teki bilinmeyen değer varsayılana döner ve uyarı gösterir.

```bash
glabby --theme tech-innovation
glabby config set-theme ocean-depths
```

`:theme` (kısaca `:th`) tema seçicisini açar. Seçiciden `:` paletiyle çıkarsanız önizlenen tema oturum boyunca kalır:

| Tuş | İşlev |
| --- | --- |
| `j` / `k` | Temayı canlı önizle |
| `enter` | Bu oturum için seçili temayı tut ve geri dön |
| `s` | Temayı config'e kaydet, tut ve geri dön |
| `esc` | Seçici açılırken aktif olan temaya dön |

## Klavye kısayolları

Her ekranda:

| Tuş | İşlev |
| --- | --- |
| `:` | Komut paleti (`tab` tamamlar, `enter` açar, `esc` kapatır) |
| `esc` | Geri |
| `:q` / `:quit` | Çık (yalın `q` uygulamayı kapatmaz; `ctrl+c` her yerden çıkar) |

Pipeline listesi (ekranı doldurur; en alta inince eski pipeline'lar yüklenir):

| Tuş | İşlev |
| --- | --- |
| `j` / `k` | Aşağı / yukarı |
| `g` / `G` | Başa / sona git |
| `/` | Ara (`esc` aramayı temizler) |
| `enter` | Pipeline grafiğini aç |
| `n` | Yeni pipeline başlat (branch/tag seçici, `spec:inputs`, `KEY=VALUE` değişkenler, onay modalı) |
| `r` | Seçili pipeline'ı yeniden dene (onay ister) |
| `c` | Çalışan pipeline'ı iptal et (onay ister) |

Proje seçici (`:projects`):

| Tuş | İşlev |
| --- | --- |
| `j` / `k` | Aşağı / yukarı |
| `enter` | Gruba gir / projeyi seç |
| `esc` | Bir üst gruba çık |
| `/` | Tüm projelerde ara (en az 2 karakter; `enter` aramayı onaylar) |
| `s` | Seçili projeyi context'in varsayılanı yap |
| `r` | Yüklenemeyen seviyeyi tekrar dene |

Context seçici (`:contexts` / `:ctx`):

| Tuş | İşlev |
| --- | --- |
| `j` / `k` | Aşağı / yukarı |
| `enter` | Oturum için seçili context'e geç |
| `s` | Seçili context'i varsayılan (`current-context`) olarak kaydet |
| `r` | Config dosyasını yeniden yükle |

Pipeline grafiği (üstte özet şerit, ortada `◀`/`▶` bağımlılık vurgulu stage/needs sütunları, altta eksenli Mini-Gantt zaman çizelgesi ve anahtar/değer job detay paneli — 140 sütun ve üzerinde yan yana, altında üst üste):

| Tuş | İşlev |
| --- | --- |
| `h` `j` `k` `l` / oklar | Job'lar ve stage'ler arasında gez |
| `enter` | Job'un logunu aç; bridge/downstream ya da upstream üzerinde o pipeline'ın grafiğini aç |
| `d` | Seçili job'un artifact'lerini indir |
| `u` | Upstream pipeline'a git |
| `n` | Stage görünümü (`[STAGES]`) ile needs/DAG görünümü (`[NEEDS]`) arasında geç |
| `t` | Alt panelde Mini-Gantt zaman çizelgesi ile canlı bölünmüş log önizlemesi arasında geç |
| `f` | Bir sonraki `failed` job'a atla |
| `r` / `R` | Seçili job'u (`r`) ya da tüm pipeline'ı (`R`) yeniden dene |
| `c` / `C` | Seçili job'u (`c`) ya da tüm pipeline'ı (`C`) iptal et |
| `p` | Manuel job'u çalıştır (isteğe bağlı `KEY=VALUE` değişkenler ve `manual_confirmation` onayıyla) |

Job logu (üstte durum rozeti, stage/runner/süre bilgisi, bölüm şeridi ve trace sparkline):

| Tuş | İşlev |
| --- | --- |
| `j` / `k`, `ctrl+d` / `ctrl+u` | Kaydır |
| `g` / `G` | Başa / sona git (`G` takibi yeniden açar) |
| `f` | Canlı takibi aç/kapat (yukarı kaydırmak takibi kapatır) |
| `space` | İmlecin altındaki bölümü katla/aç |
| `[` / `]` | Önceki / sonraki bölüm başlığına atla |
| `d` | Job'un artifact'lerini indir |
| `z` | Biten tüm bölümleri katla |
| `/`, `n` / `N` | Logda ara, sonraki/önceki eşleşme |
| `y` | İmleçteki satırı (ya da seçimi) düz metin olarak panoya kopyala (OSC 52; WSL'de ayrıca `clip.exe`) |
| `v` | Satır seçimini aç/kapat (`j`/`k`/`g`/`G`/`ctrl+d`/`ctrl+u` genişletir, `y` kopyalar, `esc` iptal eder) |
| `r` / `c` | Job'u yeniden dene (`r`, yeni job loguna geçer) ya da iptal et (`c`) |

Merge request'ler (`:merge_requests` / `:mr`; açık MR'lar, pipeline durumu, onaylar ve merge durumu):

| Tuş | İşlev |
| --- | --- |
| `enter` | MR'ın son pipeline'ının grafiğini aç |
| `a` / `u` | Onayla / onayı geri al |
| `m` | Merge formu (squash, kaynak branch'i sil, pipeline geçince merge et), sonra onay |
| `b` | Rebase |
| `d` | Draft durumunu aç/kapat |
| `S` | Durum filtresini değiştir (open, merged, closed, all) |
| `A` / `V` / `L` | Yazar / reviewer / label filtresi |
| `/` | Başlık, branch, yazar ya da `!iid` içinde ara |

Environment'lar (`:environments` / `:env`; altta deployment geçmişi ve onay kutusu):

| Tuş | İşlev |
| --- | --- |
| `tab` | Liste ile deployment paneli arasında geç |
| `enter` | Seçili deployment'ın job logunu aç |
| `a` / `x` | Bekleyen deployment'ı onayla / reddet (reddetmek için yorum zorunlu) |
| `R` | Seçili eski başarılı deployment'a geri dön (rollback, onay penceresiyle) |
| `s` | Environment'ı durdur |
| `S` | Durum filtresini değiştir (all, available, stopped) |

Job'lar (`:jobs` / `:j`; projedeki son 100 job, açılışta `failed` sekmesi):

| Tuş | İşlev |
| --- | --- |
| `1`...`5` | Sekme: failed, running, pending, manual, all |
| `enter` / `g` | Job logunu / job'un pipeline grafiğini aç |
| `d` | Job'un artifact'lerini indir |
| `r` / `c` / `p` | Yeniden dene / iptal et / manuel job'u çalıştır |
| `home` / `end` | Başa / sona git |

Zamanlanmış pipeline'lar (`:schedules` / `:sch`; cron ifadesi okunur biçimde ve bir sonraki çalışmaya geri sayım; değişken değerleri gösterilmez):

| Tuş | İşlev |
| --- | --- |
| `enter` | Son pipeline'ın grafiğini aç |
| `R` | Şimdi çalıştır |
| `space` | Aktif / pasif yap |

Runner'lar (`:runners` / `:rn`; proje ve grup runner'ları, eski sürümler sarı):

| Tuş | İşlev |
| --- | --- |
| `enter` | Bu runner'daki job'ları listele |
| `p` | Duraklat / devam ettir (maintainer yetkisi gerekir) |
| `i` | Paylaşılan (instance) runner sayısını göster/gizle |

Paketler (`:packages` / `:pkg`; projenin ya da grubunun paketleri, sayfa sayfa yüklenir ve yoklanmaz; seçili paketin kurulum komutu altta görünür):

| Tuş | İşlev |
| --- | --- |
| `enter` | Paket ekranını aç: sürümler, dosyalar ve kurulum komutları |
| `y` | Kurulum komutunu panoya kopyala (güvensiz bir ad ya da hatalı paket için kopyalamaz) |
| `S` | Proje ile grubu (alt gruplar dahil) arasında geç |
| `t` | Paket türünü değiştir (all, npm, maven, nuget, pypi, ...) |
| `/` | Sunucuda ada göre ara (`enter` uygular, `esc` temizler) |
| `r` | Yeniden yükle |

Paket ekranı (`enter`; sürümler solda, seçili sürümün dosyaları sağda, altta kurulum kutusu; 100 sütunun altında sürümler dosyaların üstüne dizilir). Başka bir sürüme geçince dosyaları 300 ms sonra tek istekle yüklenir ve sürüm başına bir kez saklanır:

| Tuş | İşlev |
| --- | --- |
| `j` / `k` | Odaktaki kutuda gez |
| `tab` | Odağı sürümler ile dosyalar arasında değiştir |
| `h` / `l` | Kurulum biçimini değiştir (maven / gradle gibi birden çok biçim varsa) |
| `y` | Gösterilen komutu kopyala (generic ve helm komutları seçili dosyayı kullanır) |
| `Y` | Seçili dosyanın SHA-256 değerini kopyala (listede yoksa kopyalamaz) |
| `d` | Seçili dosyayı indir; indirme sonunda SHA-256 listedekiyle karşılaştırılır, uyuşmazsa dosya silinir (salt okunur token da indirebilir) |
| `r` | Yeniden yükle |
| `esc` | Listeye dön |

Container registry (`:registry` / `:cr`; projenin ya da grubunun imaj depoları, sayfa sayfa yüklenir ve yoklanmaz; adresler `registry_host` ayarına uyar):

| Tuş | İşlev |
| --- | --- |
| `enter` | Deponun etiketlerini (tag) aç |
| `S` | Proje ile grubu (alt gruplar dahil) arasında geç |
| `/` | Sunucuda ada göre ara (`enter` uygular, `esc` temizler) |
| `r` | Yeniden yükle |

Etiket ekranı (en yeni önce; aynı digest'e sahip etiketler `=` ile işaretlenir; sayfa başına en fazla 20 etiket):

| Tuş | İşlev |
| --- | --- |
| `y` | `docker pull` komutunu etikete göre kopyala |
| `Y` | `docker pull` komutunu digest'e göre kopyala (digest yoksa `no digest`) |
| `s` | Sırala: en yeni / ad |
| `/` | Sunucuda etiket adına göre ara |
| `esc` | Listeye dön |

Güvensiz bir etiket adı için komut kopyalanmaz. Kopyalanan adres, sunucunun verdiği konumun proje yolunun içinde olmasını gerektirir; sunucu adı (host) doğrulanamadığından `registry_host` ayarı kopyalanan adresin sunucusunu sabitler. Kopyalama bir yazma işlemi değildir; salt okunur token da kullanabilir.

pip ve curl komutları POSIX kabuk (sh, bash, zsh; Windows'ta Git Bash veya WSL) içindir; PowerShell'de pip `$env:PIP_INDEX_URL` değişkenini okuyabilir. Komutlar token'ın kendisini asla içermez. pip komutu dizinden yalnızca wheel kurar (`--only-binary=:all:`): yalnızca sdist olarak yayımlanan paketler (ya da böyle bir bağımlılığı olanlar) bu komutla kurulamaz.

Rate limit (`:ratelimit` / `:rl`; hiç API isteği yapmaz): API bütçesi, poll yavaşlatma seviyesi (×2 %50 altında, ×4 %20 altında, ×8 %5 altında), son 60 dakikanın istek grafiği, 429/5xx olayları ve aktif abonelikler. `enter` aboneliğin sahibi olan ekrana döner.

Hakkında (`:about` / `:ab`; proje gerekmez): sürüm, build, lisans, oturum (context, sunucunun sürümü ve türü, kullanıcı, token'ın kaynağı ve yetkisi), kullanılan dosyalar, bağlantılar ve tanılama bilgisi. Ekran açılırken sunucuya tek bir GraphQL isteği gider; yoklama, güncelleme denetimi ya da tarayıcı yoktur. Token'ın kendisi gösterilmez, yalnızca nereden geldiği (`keyring`, `GITLAB_TOKEN`, `glab`) ve ne yapabildiği.

| Tuş | İşlev |
| --- | --- |
| `j`/`k` | Bağlantı seç |
| `enter` | Seçili bağlantıyı kopyala (`copied link`) |
| `y` | Tanılama bilgisini kopyala (`copied diagnostics`) |

Kopyalanan tanılama üç satırdır: sürüm ile derleme, sunucu sürümü ile token türü, terminal ile tema. Kullanıcı adı, sunucu adı, proje, context ve dosya yolu içermez; bu yüzden herkese açık bir issue'ya olduğu gibi yapıştırılabilir.

Listelerde `j`/`k` gezinir, çoğunda `/` arar.

Yazma kısayolları yalnızca `api` yetkili token ile etkindir; salt okunur token ile üst çubukta `[ro]` gösterilir ve her yazma işlemi önce onay ister ya da bir form açar. Formlarda `tab`/`shift+tab` alan değiştirir, `ctrl+a`/`ctrl+d` değişken satırı ekler/siler, `ctrl+s` gönderir, `esc` iptal eder.

Grafiği ya da logu açık olan pipeline veya job bittiğinde bir mesaj gösterilir ve terminal zili çalar (`--no-bell` zili kapatır).

## Telemetri

Telemetri varsayılan olarak **kapalıdır**. İlk açılışta bir kez sorulur ve varsayılan cevap "hayır"dır (`n`, `esc` ya da `enter`). Yalnızca "evet" derseniz günde bir kez anonim sayaçlar gönderilebilir. Bir sayım dönemini yalnızca `config set-telemetry`, `telemetry reset` ve ilk açılıştaki soru bitirir; config'i elle düzenlemek bitirmez.

Gönderilen: rastgele bir kurulum kimliği (makineden ya da kullanıcıdan türetilmez), sürüm, işletim sistemi ve mimari, günlük ekran ve eylem sayıları, aktif tema.

Gönderilen veri IP adresi, token, host, grup, proje, branch, MR ya da job adı, log metni, kullanıcı adı ve e-posta içermez. `glabby telemetry show` bir endpoint göstermiyorsa bu sürüm hiçbir yere veri göndermez.

Örnek (günde bir kez gönderilen gövde):

```json
{
  "schema": 1,
  "install_id": "3f1c9a2e-7b4d-4e21-9c0a-5d8e1f6a2b70",
  "day": "2027-01-04",
  "version": "1.0.0",
  "os": "linux",
  "arch": "amd64",
  "screens": {"pipelines": 14, "pipeline": 9, "joblog": 6},
  "actions": {"retry_job": 2, "copy_text": 1},
  "theme": "tech-innovation"
}
```

Ne gönderileceğini her zaman görebilirsiniz:

```bash
glabby telemetry show     # durum, endpoint ve gönderilecek tam JSON
glabby telemetry reset    # yeni kurulum kimliği, bekleyen sayaçlar silinir
```

Kapatmanın üç yolu:

1. `glabby config set-telemetry off`: kalıcı olarak kapatır ve bekleyen sayaçları siler (`on` ile tekrar açılır).
2. `DO_NOT_TRACK=1` ortam değişkeni (boş ya da `0` dışındaki her değer): config ne derse desin hiçbir şey kaydedilmez ya da gönderilmez.
3. `--no-telemetry` bayrağı: yalnızca o çalıştırma için aynı etkiyi verir.

## Ağ sorunları

Bazı ağlar, post-quantum anahtar paylaşımı (`X25519MLKEM768`) yüzünden büyüyen TLS ClientHello paketini düşürür. Belirti: `net/http: TLS handshake timeout` hatası (`curl` çalışırken uygulama ve `glab` bağlanamaz).

Uygulama bu durumda isteği otomatik olarak post-quantum anahtar paylaşımı olmadan bir kez daha dener ve sonraki isteklerde aynı yolu kullanır. Post-quantum varsayılan olarak açık kalır. Kapatmaya zorlamak için (`glab`, `go` ve uygulama için):

```bash
export GODEBUG=tlsmlkem=0
```

## Geliştirme

```bash
export PATH=/usr/local/go/bin:$HOME/go/bin:$PATH   # Go yolunuza göre uyarlayın
make build
make test      # go test -race ./...
make lint      # golangci-lint
make run ARGS="--project group/project"
```

## Katkı

Hata bildirimi ve öneriler için [issue](https://gitlab.com/yagizkambak/glabby/-/issues) açabilirsiniz; `:about` ekranında `y` ile kopyalanan tanılama bilgisini ekleyin. Güvenlik açıkları için [SECURITY.md](SECURITY.md) dosyasına bakın.

## Lisans

glabby bağımsız bir projedir; GitLab Inc. ile bağlantılı değildir, onun tarafından desteklenmez ya da onaylanmaz. GitLab, GitLab Inc.'in ticari markasıdır.

Apache License 2.0. Ayrıntılar [LICENSE](LICENSE) ve [NOTICE](NOTICE) dosyalarında. Sürüm notları [CHANGELOG.md](CHANGELOG.md) dosyasında, atıf bilgisi ise [CITATION.cff](CITATION.cff) dosyasında.

## Deneysel özellikler

Deneysel özellikler `config.yaml` içindeki `experimental: [isim, ...]` anahtarıyla ya da yinelenebilir `--experimental İSİM` bayrağıyla açılır. Varsayılan olarak hiçbiri açık değildir. Bilinmeyen bir bayrak değeri başlangıçta hata verir; config içindeki bilinmeyen isim uyarı olarak gösterilir ve yok sayılır.

`celebrate`: production'a başarılı bir deploy olduğunda (`:environments` ekranında ortam adının üzerinden geçen bir parıltı ve `✓ production deployed <ref>` bildirimi) ve 15-31 Aralık arasında günün ilk başarılı pipeline'ında (üst çubukta kar taneleri) kısa bir kutlama gösterir. Her kutlama 10 dakikada en fazla bir kez oynar. Ses için ek olarak `celebrate_sound: true` gerekir; `--no-bell` sesi her zaman kapatır, SSH oturumunda ses hiç çalmaz. Ses sistemdeki çalıcıyla (`powershell`, `afplay`, `aplay` ya da `paplay`) çalınır; melodiler kodda nota olarak tutulur, hiçbir ses dosyası gönderilmez.
