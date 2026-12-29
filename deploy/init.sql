-- MySQL 官方镜像仅在空数据卷上执行初始化脚本，已有数据由 GORM 负责迁移。
CREATE DATABASE IF NOT EXISTS app DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
