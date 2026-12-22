DROP TABLE IF EXISTS contract_clause_usages;
DROP TABLE IF EXISTS contract_clauses;
DROP TABLE IF EXISTS contract_amendments;
DROP TABLE IF EXISTS contracts;
DROP TABLE IF EXISTS document_extractions;
DROP TABLE IF EXISTS document_pages;
DROP TABLE IF EXISTS document_versions;
DROP FUNCTION IF EXISTS document_versions_protect_content();
DROP TABLE IF EXISTS documents;
-- btree_gist permanece instalada: outra migração pode depender dela e removê-la não desfaz nada desta.
