# Library reservations

These four graphical Mermaid views describe a fictional library. Arrows show who initiates each interaction. The component and code views focus on accepting a reservation.

## Library context view

<!-- draw-mermaid: examples/context.mmd -->
```mermaid
flowchart TD
    reader(["Reader<br/>Person · borrows books"])
    library["Library<br/>Software system · tracks loans"]
    mail["Mail service<br/>External system · delivers reminders"]
    reader -->|Reserves books via web| library
    library -->|Sends due dates via HTTPS| mail
```

## Library container view

<!-- draw-mermaid: examples/container.mmd -->
```mermaid
flowchart LR
    reader(["Reader<br/>Person · borrows books"])
    subgraph library["Library · Software system"]
        api["Loan web app<br/>Container · Go<br/>Manages reservations"]
        db[("Loan store<br/>Container · PostgreSQL<br/>Stores reservations")]
        api -->|Reads and writes loans via SQL| db
    end
    mail["Mail service<br/>External system<br/>Delivers reminders"]
    reader -->|Reserves books via HTTPS| api
    api -->|Sends due dates via HTTPS| mail
```

## Loan web app component view

<!-- draw-mermaid: examples/component.mmd -->
```mermaid
flowchart TD
    subgraph api["Loan web app · Go container"]
        handler["Reservation handler<br/>Component · Go HTTP<br/>Validates requests"]
        service["Loan service<br/>Component · Go<br/>Applies borrowing rules"]
        repo["Loan repository<br/>Component · Go SQL<br/>Persists reservations"]
        handler -->|Requests a reservation| service
        service -->|Saves accepted loans| repo
    end
    db[("Loan store<br/>Container · PostgreSQL<br/>Stores reservations")]
    repo -->|Inserts loans via SQL| db
```

## Loan service code view

<!-- draw-mermaid: examples/code.mmd -->
```mermaid
classDiagram
    class LoanService {
        +Reserve(bookID, readerID) error
    }
    class LoanRepository {
        <<interface>>
        +Save(Loan) error
    }
    class SQLRepository {
        +Save(Loan) error
    }
    LoanService --> LoanRepository : saves approved loans
    SQLRepository ..|> LoanRepository : implements
```
