# C4 architecture views

Choose a question and zoom level before choosing syntax. Start with the smallest useful set of [C4 diagrams](https://c4model.com/diagrams). See the [library example](gallery.md) for a consistent drill-down.

| Reader question | Scope | Include |
| --- | --- | --- |
| Who uses it and what depends on it? | System context | One focal software system, people and directly connected external systems. Keep implementation details out. |
| Where does each responsibility run? | Container | Open one software system boundary. Show applications, services and data stores with responsibilities and technology. A C4 container can be a desktop app or database, regardless of packaging. |
| How does one application work? | Component | Open one container boundary. Show cohesive components with interfaces, relevant callers and neighboring containers. |
| Which types implement a component? | Code | Zoom into one component using a class diagram or small dependency graph. Match actual names, signatures and dependency directions. Omit boilerplate. |

For a landscape, show peer systems in an organization. For a dynamic view, trace one scenario with numbered calls or a sequence diagram. For deployment, name one environment and nest running instances in the relevant infrastructure nodes. Keep infrastructure separate from the static logical views.

Give each view a title naming its scope and level. Label each element with its name, kind and concise responsibility. Use directed, verb-led relationships and known protocols where relevant. Explain symbols and colors in a key. Keep labels meaningful in monochrome. Check that every zoomed view maps back to its parent, stores stay inside their ownership boundary and external dependencies stay outside. Verify names and calls against code, configuration or the supplied design. Flag unknowns.

For GitHub use ordinary Mermaid flowcharts with subgraphs for boundaries, and class diagrams for code. If explicitly requested and tested on the target renderer, [Mermaid C4 syntax](https://mermaid.js.org/syntax/c4.html) supports C4Context, C4Container, C4Component, C4Dynamic and C4Deployment. This syntax is experimental. For terminals, flatten groups into named nodes and put scope, technologies and a short key in adjacent prose. Split dense views by responsibility.
