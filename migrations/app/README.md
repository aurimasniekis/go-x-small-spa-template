Migrations of the product's own tables: `0001_<name>.sql`, `0002_<name>.sql` and so on.
They run after the template's (`../core`) and are recorded in `app_migrations`.
Never edit a migration that was released: its checksum is checked at every start.
