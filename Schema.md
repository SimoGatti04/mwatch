```mermaid
flowchart TD
    S[Seer] -->|watchlist| M[mwatch]
    J[Jellyfin] --> |catalogo|M
    M-->WC[watchlist condivisa]
    U[utenti]-->WC
    WC-->I[importazione]
    I-->|automaticamente|IA[importa film presenti in entrambe le watchlist personali]
    I-->|manualmente|IM[importa film della watchlist dell'altro]
    WC-->A{modalità swipe}
    A-->|programmed|AP[swipe tra film in watchlist personale + condivisa + catalogo]
    A-->|instant|AI[swipe tra film solo in catalogo]
    AP-->MTC{match}
    MTC-->|condivisa|CND[metti in download]
    MTC-->|personale|PRS[aggiungi a condivisa e metti in download]
    MTC-->|catalogo|CTL[suggerisci riproduzione]
    AI-->|match|CTL
    WC-->|rileva visione avvenuta|RM[rimuovi da watchlist condivisa]
    
```